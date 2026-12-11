package console

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"juicefs-console/internal/jfsclient"
)

func TestMountProxyStreamingAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const workerKey, token = "private-key", "volume-token"
	metadata := jfsclient.NewMetadataClient(t.TempDir(), "", 4, true)
	defer metadata.Close()
	listener, err := net.Listen("unix", metadata.Socket)
	if err != nil {
		t.Fatal(err)
	}
	canceled := make(chan struct{})
	backend := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Djfs-Worker-Key") != workerKey || r.Header.Get("Authorization") != "" {
			http.Error(w, "invalid worker credentials", 401)
			return
		}
		switch r.URL.Path {
		case "/worker-state":
			_, _ = io.WriteString(w, `{"Protocol":1,"Bucket":"bucket","Format":{"UUID":"uuid","Name":"volume","Storage":"s3","Bucket":"bucket"}}`)
		case "/DumpMeta":
			data, _ := io.ReadAll(r.Body)
			w.Header().Set("Trailer", "X-Djfs-Dump")
			w.Header().Set("X-Djfs-Handoff", "13")
			_, _ = w.Write(bytes.Repeat(data, 96<<10))
			w.Header().Set("X-Djfs-Dump", "ok")
		case "/NextEvent":
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = w.Write([]byte{1})
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			close(canceled)
		default:
			http.Error(w, "unexpected operation", 400)
		}
	})}
	go backend.Serve(listener)
	defer backend.Close()
	runner := jfsclient.Runner{Metadata: metadata}
	setting := jfsclient.Setting{UUID: "uuid", Name: "volume", Storage: "s3", Bucket: "bucket"}
	worker, err := runner.ReconnectMountWorker(ctx, ctx, metadata.Socket, workerKey, setting, "bucket")
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Detach()
	s := &server{ctx: ctx}
	session := s.newMountSession("session", worker, mountRecord{Setting: setting, Token: sha256.Sum256([]byte(token))})
	s.mounts.sessions.Store("session", session)
	frontend := httptest.NewTLSServer(s.routes())
	defer frontend.Close()
	post := func(ctx context.Context, op string, marker byte) (*http.Response, error) {
		r, err := http.NewRequestWithContext(ctx, "POST", frontend.URL+"/mount/v1/volume/session/"+op, bytes.NewReader([]byte{marker}))
		if err != nil {
			return nil, err
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Djfs-Worker-Key", "untrusted")
		return frontend.Client().Do(r)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			res, err := post(ctx, "DumpMeta", byte(i))
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 || !bytes.Equal(data, bytes.Repeat([]byte{byte(i)}, 96<<10)) ||
				res.Trailer.Get("X-Djfs-Dump") != "ok" || res.Header.Get("X-Djfs-Handoff") != "" {
				t.Errorf("stream %d: status %d, length %d, error %v", i, res.StatusCode, len(data), err)
			}
		})
	}
	wg.Wait()

	poll, stopPoll := context.WithCancel(ctx)
	defer stopPoll()
	res, err := post(poll, "NextEvent", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b [1]byte
	if _, err = io.ReadFull(res.Body, b[:]); err != nil || b[0] != 1 {
		t.Fatal("stream did not flush its first byte", err)
	}
	stopPoll()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("frontend cancellation did not reach the metadata request")
	}
}
