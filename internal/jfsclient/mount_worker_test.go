package jfsclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestReconnectMountWorkerRetainsIdentityAndReleasesAttachment(t *testing.T) {
	key := "private-test-key"
	socket := filepath.Join(t.TempDir(), "worker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var stopped, probes atomic.Int32
	site := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Djfs-Worker-Key") != key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"Protocol": 1, "Bucket": "internal", "Handoff": 17,
				"Format": map[string]any{"UUID": "volume-uuid", "Name": "demo", "Storage": "s3", "Bucket": "external", "Shards": 3}})
		case http.MethodPatch:
			probes.Add(1)
			w.WriteHeader(204)
		case http.MethodDelete:
			stopped.Add(1)
			w.WriteHeader(204)
		default:
			w.WriteHeader(204)
		}
	})}
	go site.Serve(listener)
	defer site.Close()
	r := &Runner{}
	setting := Setting{Name: "demo", UUID: "volume-uuid", Storage: "s3", Bucket: "internal", Shards: 3}
	attach := func(ctx context.Context, key string, f Setting) (*MountWorker, error) {
		return r.ReconnectMountWorker(t.Context(), ctx, socket, key, f, "external")
	}
	if _, err := attach(t.Context(), "bad", setting); !errors.Is(err, ErrMountWorkerGone) {
		t.Fatal("unrelated worker accepted", err)
	}
	mismatch := setting
	mismatch.Shards = 1
	if _, err := attach(t.Context(), key, mismatch); !errors.Is(err, ErrMountWorkerGone) {
		t.Fatal("mismatched layout accepted", err)
	}
	lifetime, cancel := context.WithCancel(t.Context())
	defer cancel()
	original, err := attach(lifetime, key, setting)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	<-original.Done
	recovered, err := attach(t.Context(), key, setting)
	if err != nil || recovered.Handoff != 17 || stopped.Load() != 0 {
		t.Fatalf("reattachment failed: %v", err)
	}
	if err := recovered.Probe(t.Context()); err != nil || probes.Load() != 1 {
		t.Fatal("active client did not renew lease", err)
	}
	recovered.Stop()
	select {
	case <-recovered.Done:
	case <-time.After(time.Second):
		t.Fatal("stop returned without terminating attachment")
	}
	if stopped.Load() != 1 {
		t.Fatal("worker was not revoked")
	}
}

func TestMountWorkerMissingSocket(t *testing.T) {
	err := StopMountWorker(t.Context(), filepath.Join(t.TempDir(), "missing"), "key")
	if !errors.Is(err, ErrMountWorkerGone) {
		t.Fatal(err)
	}
}
