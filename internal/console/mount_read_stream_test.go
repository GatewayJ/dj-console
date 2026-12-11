package console

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

const readStreamProtocol = "djfs-read-v1"

type readStreamSite struct {
	console        *server
	frontend       *httptest.Server
	stop           context.CancelFunc
	token, id, key string
	upgrades       atomic.Int32
	deleted        chan struct{}
	blocked        chan struct{}
}

// The Console proxies opaque binary frames. Exercise both live sockets and
// reply with the original payload so a buffered or truncated frame is visible.
func (s *readStreamSite) serveWorker(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" || r.Header.Get("X-Djfs-Worker-Key") != s.key {
		http.Error(w, "invalid worker key", http.StatusUnauthorized)
		return
	}
	const format = `{"UUID":"uuid","Name":"volume","Storage":"s3","Bucket":"bucket"}`
	switch r.URL.Path {
	case "/worker-state":
		if r.Method == http.MethodDelete {
			close(s.deleted)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = io.WriteString(w, `{"Protocol":1,"Handoff":77,"Bucket":"bucket","Format":`+format+"}")
	case "/volume-format":
		if r.Method != http.MethodPut || r.Header.Get("X-Djfs-Sid") != "77" || r.Header.Get("X-Djfs-Resume-Key") != "handoff" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		_, _ = io.WriteString(w, format)
	case "/Lookup":
		_, _ = io.WriteString(w, "ordinary RPC")
	case "/read-stream":
		if r.Method != http.MethodPost || r.Proto != "HTTP/1.1" || r.Header.Get("Upgrade") != readStreamProtocol || r.Header.Get("Connection") != "Upgrade" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		s.upgrades.Add(1)
		_, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+readStreamProtocol+"\r\n\r\n")
		for err == nil {
			var header [5]byte
			if _, err = io.ReadFull(rw.Reader, header[:]); err != nil || (header[0] != 1 && header[0] != 2) {
				return
			}
			n := binary.BigEndian.Uint32(header[1:])
			if n == 0 || n > 65536 {
				return
			}
			if n == 1 {
				// A pipelined caller can stop consuming the replies. Generate
				// full-sized frames until backpressure reaches the Unix socket.
				if _, err = rw.Reader.ReadByte(); err != nil {
					return
				}
				reply := make([]byte, 4+65536)
				binary.BigEndian.PutUint32(reply, 65536)
				_ = conn.SetWriteDeadline(time.Now().Add(150 * time.Millisecond))
				_, err = conn.Write(reply)
				if e, ok := err.(net.Error); ok && e.Timeout() {
					close(s.blocked)
				}
				continue
			}
			if _, err = conn.Write(header[1:]); err != nil {
				return
			}
			_, err = io.CopyN(conn, rw.Reader, int64(n))
		}
	default:
		http.NotFound(w, r)
	}
}

func newReadStreamSite(t *testing.T, shared bool) *readStreamSite {
	t.Helper()
	dir, err := os.MkdirTemp("", "djfs-read-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	files, err := openMountRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(files.close)
	ctx, stop := context.WithCancel(t.Context())
	p := filesystem.Profile{Name: "volume", MetaURL: "postgres://reader@db/volume"}
	s := &server{ctx: ctx, mountFiles: files, profiles: map[string]filesystem.Profile{p.Name: p}}
	s.stateConfig.KeyFile = filepath.Join(dir, "key")
	if err := os.WriteFile(s.stateConfig.KeyFile, make([]byte, 32), 0600); err != nil {
		t.Fatal(err)
	}
	site := &readStreamSite{console: s, stop: stop, key: rand.Text(), id: rand.Text(), deleted: make(chan struct{}), blocked: make(chan struct{})}
	site.token, err = s.mountToken(p, "uuid")
	if err != nil {
		t.Fatal(err)
	}
	metadata := jfsclient.NewMetadataClient(dir, "", 4, true)
	t.Cleanup(metadata.Close)
	socket := metadata.Socket
	if !shared {
		socket = files.socket(site.id)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	backend := &http.Server{Handler: http.HandlerFunc(site.serveWorker)}
	go backend.Serve(listener)
	t.Cleanup(func() { _ = backend.Close() })
	s.runtime = &jfsclient.Runner{Metadata: metadata}
	setting := jfsclient.Setting{Name: p.Name, UUID: "uuid", Storage: "s3", Bucket: "bucket"}
	worker, err := s.runtime.ReconnectMountWorker(ctx, ctx, socket, site.key, setting, "bucket")
	if err != nil {
		t.Fatal(err)
	}
	_, access, hash, err := mountOptions(json.RawMessage(`{"Sid":77}`), p.MountAccess)
	if err != nil {
		t.Fatal(err)
	}
	m := s.newMountSession(site.id, worker, mountRecord{Setting: setting, Shared: shared, Token: sha256.Sum256([]byte(site.token)), ConfigHash: hash, Access: access})
	if !s.mounts.track() || !s.publishMount(site.id, m, p) {
		t.Fatal("failed to register mount")
	}
	s.watchMount(site.id, m, worker)
	site.frontend = httptest.NewTLSServer(s.routes())
	t.Cleanup(func() {
		stop()
		site.frontend.Close()
		s.mounts.wait()
	})
	return site
}

func (s *readStreamSite) request(t *testing.T, path, token, upgrade, body string) *http.Response {
	t.Helper()
	return s.requestSlot(t, path, token, upgrade, body, "")
}

func (s *readStreamSite) requestSlot(t *testing.T, path, token, upgrade, body, slot string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", s.frontend.URL+"/mount/v1/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Djfs-Worker-Key", "untrusted")
	if slot != "" {
		req.Header.Set("X-Djfs-Read-Slot", slot)
	}
	if upgrade != "" {
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", upgrade)
	}
	res, err := s.frontend.Client().Transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

func (s *readStreamSite) open(t *testing.T) io.ReadWriteCloser {
	t.Helper()
	res := s.request(t, "volume/"+s.id+"/read-stream", s.token, readStreamProtocol, "")
	stream, ok := res.Body.(io.ReadWriteCloser)
	if !ok || res.StatusCode != 101 || res.TLS == nil || res.Proto != "HTTP/1.1" || res.Header.Get("Upgrade") != readStreamProtocol {
		t.Fatalf("upgrade failed: %s %s", res.Proto, res.Status)
	}
	for _, code := range []byte{1, 2} {
		frame := []byte{code, 0, 0, 0, 3, 0x92, code, 0xc0}
		if _, err := stream.Write(frame); err != nil {
			t.Fatal(err)
		}
		var reply [7]byte
		if _, err := io.ReadFull(stream, reply[:]); err != nil || !bytes.Equal(frame[1:], reply[:]) {
			t.Fatalf("opcode %d returned %x: %v", code, reply, err)
		}
	}
	return stream
}

func assertReadStreamClosed(t *testing.T, stream io.ReadWriteCloser) {
	t.Helper()
	closed := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := stream.Read(b[:])
		closed <- err
	}()
	select {
	case err := <-closed:
		if err == nil {
			t.Fatal("received data after session termination")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upgraded TLS connection remained open")
	}
}

func (s *readStreamSite) waitForShutdown(t *testing.T) {
	t.Helper()
	drained := make(chan struct{})
	go func() {
		s.console.mounts.wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(2 * time.Second):
		t.Fatal("Console shutdown blocked on read stream")
	}
}

func TestMountReadStreamAuthenticationAndLimit(t *testing.T) {
	s := newReadStreamSite(t, true)
	path := "volume/" + s.id + "/read-stream"
	for _, tc := range []struct {
		path, token, protocol, body string
		status                      int
	}{
		{path, "wrong", readStreamProtocol, "", 401},
		{"other/" + s.id + "/read-stream", s.token, readStreamProtocol, "", 401},
		{"volume/missing/read-stream", s.token, readStreamProtocol, "", 410},
		{path, s.token, "", "", 400},
		{path, s.token, "invalid", "", 400},
		{path, s.token, readStreamProtocol, "body", 400},
	} {
		res := s.request(t, tc.path, tc.token, tc.protocol, tc.body)
		if res.StatusCode != tc.status || res.Header.Get("Cache-Control") != "no-store" ||
			(tc.status == 401 && res.Header.Get("WWW-Authenticate") == "") {
			t.Errorf("expected %d, received %d with %v", tc.status, res.StatusCode, res.Header)
		}
		_ = res.Body.Close()
	}
	if s.upgrades.Load() != 0 {
		t.Fatal("invalid upgrade reached the worker")
	}
	stream := s.open(t)
	res := s.request(t, path, s.token, readStreamProtocol, "")
	if res.StatusCode != 409 || s.upgrades.Load() != 1 {
		t.Fatalf("second stream accepted: %d", res.StatusCode)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		v, ok := s.console.mounts.sessions.Load(s.id)
		if !ok {
			t.Fatal("closing the stream removed its session")
		}
		m := v.(*mountSession)
		m.stateMu.Lock()
		available := m.streamCancel[0] == nil
		m.stateMu.Unlock()
		if available {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("closed stream still occupies session")
		}
		time.Sleep(time.Millisecond)
	}
	s.open(t)
}

func TestMountReadStreamShutdown(t *testing.T) {
	s := newReadStreamSite(t, true)
	stream := s.open(t)
	s.stop()
	assertReadStreamClosed(t, stream)
	s.waitForShutdown(t)
	select {
	case <-s.deleted:
		t.Fatal("Console shutdown revoked the worker")
	default:
	}
}

func TestMountReadStreamRevocation(t *testing.T) {
	s := newReadStreamSite(t, true)
	stream := s.open(t)
	s.console.closeMountsIf(func(m *mountSession) bool { return m.setting.Name == "volume" })
	assertReadStreamClosed(t, stream)
	select {
	case <-s.deleted:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not receive revocation")
	}
	if res := s.request(t, "volume/"+s.id+"/read-stream", s.token, readStreamProtocol, ""); res.StatusCode != 410 {
		t.Fatalf("revoked mount returned %d", res.StatusCode)
	}
}

func TestMountReadStreamHandoffAndLegacyFallback(t *testing.T) {
	for _, shared := range []bool{false, true} {
		s := newReadStreamSite(t, shared)
		res := s.request(t, "volume/open", s.token, "", `{"Config":{"Sid":77},"Info":{},"ResumeKey":"handoff"}`)
		var hello struct {
			ID                  string
			ReadStream, Resumed bool
		}
		if err := json.NewDecoder(res.Body).Decode(&hello); err != nil || res.StatusCode != 200 || hello.ID != s.id || !hello.Resumed || hello.ReadStream != shared {
			t.Fatalf("shared=%t status=%d handshake=%+v err=%v", shared, res.StatusCode, hello, err)
		}
		if !shared {
			res = s.request(t, "volume/"+s.id+"/read-stream", s.token, readStreamProtocol, "")
			if res.StatusCode != 400 || s.upgrades.Load() != 0 {
				t.Fatal("legacy worker received an upgrade")
			}
		}
		res = s.request(t, "volume/"+s.id+"/Lookup", s.token, "", "request")
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || string(data) != "ordinary RPC" {
			t.Fatalf("fallback failed: %d %v", res.StatusCode, err)
		}
	}
}

func TestMountReadStreamBackendEOF(t *testing.T) {
	s := newReadStreamSite(t, true)
	stream := s.open(t)
	// The metadata server closes idle streams independently of the client.
	// A rejected opcode lets the peer take the same close path immediately.
	if _, err := stream.Write([]byte{9, 0, 0, 0, 1}); err != nil {
		t.Fatal(err)
	}
	assertReadStreamClosed(t, stream)
	s.stop()
	s.waitForShutdown(t)
}

func TestMountReadStreamBlockedClient(t *testing.T) {
	s := newReadStreamSite(t, true)
	stream := s.open(t)
	if _, err := stream.Write(bytes.Repeat([]byte{1, 0, 0, 0, 1, 0xc0}, 512)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not block the worker")
	}
	s.stop()
	s.waitForShutdown(t)
}

func TestMountConcurrentReadStreams(t *testing.T) {
	s := newReadStreamSite(t, true)
	path := "volume/" + s.id + "/read-stream"
	request := func(slot, token string, status int) *http.Response {
		t.Helper()
		res := s.requestSlot(t, path, token, readStreamProtocol, "", slot)
		if res.StatusCode != status {
			t.Fatalf("slot %q: %d, want %d", slot, res.StatusCode, status)
		}
		return res
	}
	request("1", "wrong", 401)
	for _, v := range []string{"-1", "16", "bad"} {
		request(v, s.token, 400)
	}
	first := s.open(t)
	second := request("1", s.token, 101).Body.(io.ReadWriteCloser)
	request("1", s.token, 409)
	request("0", s.token, 409)
	if s.upgrades.Load() != 2 {
		t.Fatal("unexpected backend upgrade count")
	}
	s.stop()
	assertReadStreamClosed(t, first)
	assertReadStreamClosed(t, second)
	s.waitForShutdown(t)
	if len(extraReadStreams) != 0 {
		t.Fatal("read capacity leaked on shutdown")
	}
}
