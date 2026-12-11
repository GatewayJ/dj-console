package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDJFSReadStreamUpgradeAndReuse(t *testing.T) {
	var upgrades, reads atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/warmup" {
			if r.ProtoMajor != 2 {
				t.Error("expected ordinary requests to negotiate HTTP/2")
			}
			return
		}
		if r.ProtoMajor != 1 || r.Method != "POST" || r.URL.Path != "/original/read-stream" ||
			r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Upgrade") != readProtocol {
			t.Errorf("unexpected stream negotiation: %s %s", r.Proto, r.URL.Path)
			http.Error(out, "bad upgrade", 400)
			return
		}
		upgrades.Add(1)
		c, rw, err := http.NewResponseController(out).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+readProtocol+"\r\n\r\n")
		for _, op := range []byte{1, 2, 1} {
			var frame [6]byte
			if _, err := io.ReadFull(rw.Reader, frame[:]); err != nil || frame != [6]byte{op, 0, 0, 0, 1, 42} {
				t.Errorf("frame %v, %v", frame, err)
				return
			}
			reads.Add(1)
			_, _ = c.Write([]byte{0, 0, 0, 1, op})
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	m := recoveringClient(t, server.URL)
	m.client = server.Client()
	res, err := m.client.Get(server.URL + "/warmup")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	m.reads = &mountReadStream{}
	defer m.reads.close()
	for _, op := range []string{"GetAttr", "Lookup", "GetAttr"} {
		res, err := m.post(t.Context(), m.id+op, []byte{42})
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || !bytes.Equal(data, []byte{readOpcode(op)}) {
			t.Fatalf("reply %v: %v", data, err)
		}
	}
	if m.reads.try(t.Context(), m, "GetXattr", mountPayload{raw: []byte{42}}) != nil {
		t.Fatal("sent an extended opcode without negotiation")
	}
	if upgrades.Load() != 1 || reads.Load() != 3 {
		t.Fatalf("upgrades %d reads %d", upgrades.Load(), reads.Load())
	}
}

func TestDJFSReadStreamUnavailable(t *testing.T) {
	var upgrades, requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/original/read-stream":
			upgrades.Add(1)
			http.Error(w, "unsupported", 400)
		case "/original/Lookup", "/original/GetAttr", "/original/Unlink":
			requests.Add(1)
			_, _ = w.Write([]byte{1})
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	m := recoveringClient(t, server.URL)
	m.reads = &mountReadStream{}
	for _, op := range []string{"Unlink", "Lookup", "GetAttr"} {
		res, err := m.post(t.Context(), m.id+op, []byte{7})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if op == "Unlink" && upgrades.Load() != 0 {
			t.Fatal("mutation negotiated a read stream")
		}
	}
	if upgrades.Load() != 1 || requests.Load() != 3 {
		t.Fatal("upgrade retries or missing fallback")
	}
}

func TestDJFSReadStreamCancellationAndContention(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	_ = server.SetDeadline(time.Now().Add(3 * time.Second))
	s := &mountReadStream{conn: client}
	defer s.close()
	m := recoveringClient(t, "http://127.0.0.1:1")
	m.reads = s
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	res := make(chan error, 1)
	go func() { _, err := m.post(ctx, m.id+"Lookup", []byte{42}); res <- err }()
	var request [6]byte
	if _, err := io.ReadFull(server, request[:]); err != nil {
		t.Fatal(err)
	}
	if s.try(t.Context(), m, "GetAttr", mountPayload{raw: []byte{42}}) != nil {
		t.Fatal("a second caller used a busy connection")
	}
	cancel()
	select {
	case err := <-res:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocking stream read was not canceled")
	}
	if s.conn != nil {
		t.Fatal("canceled stream remained open")
	}
}

func TestDJFSReadStreamInterruptedReply(t *testing.T) {
	var normal atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/original/Lookup" {
			t.Errorf("unexpected operation %s", r.URL.Path)
		}
		normal.Add(1)
		_, _ = w.Write([]byte{42})
	}))
	defer server.Close()
	for _, n := range []uint32{0, 2, maxReadFrame + 1} {
		m := recoveringClient(t, server.URL)
		client, peer := net.Pipe()
		m.reads = &mountReadStream{conn: client}
		go func() {
			defer peer.Close()
			_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
			var req [6]byte
			_, _ = io.ReadFull(peer, req[:])
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], n)
			_, _ = peer.Write(header[:])
		}()
		res, err := m.post(t.Context(), m.id+"Lookup", []byte{1})
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || !bytes.Equal(data, []byte{42}) || m.reads.conn != nil {
			t.Fatalf("unexpected reply %v, %v", data, err)
		}
	}
	if normal.Load() != 3 {
		t.Fatalf("unexpected fallback count %d", normal.Load())
	}
}

func TestDJFSConcurrentReadStreams(t *testing.T) {
	if len(newMountReadStream(0).extra) != 0 || len(newMountReadStream(9999).extra) != 15 {
		t.Fatal("read stream negotiation escaped its bounds")
	}
	m := recoveringClient(t, "http://127.0.0.1:1")
	s := newMountReadStream(3)
	m.reads = s
	defer s.close()
	// Simulate a slow query and an unavailable slot. A second reader must
	// still use the remaining connection without disturbing the first.
	s.extra[0].retry = time.Now().Add(time.Minute)
	first, peer := net.Pipe()
	defer peer.Close()
	s.conn = first
	second, other := net.Pipe()
	defer other.Close()
	s.extra[1].conn = second
	for _, c := range []net.Conn{peer, other} {
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstDone := make(chan *http.Response, 1)
	go func() { firstDone <- s.try(ctx, m, "GetAttr", mountPayload{raw: []byte{10}}) }()
	var request [6]byte
	if _, err := io.ReadFull(peer, request[:]); err != nil || request[5] != 10 {
		t.Fatalf("first frame %v %v", request, err)
	}
	secondDone := make(chan *http.Response, 1)
	go func() { secondDone <- s.try(t.Context(), m, "Lookup", mountPayload{raw: []byte{20}}) }()
	if _, err := io.ReadFull(other, request[:]); err != nil || request[5] != 20 {
		t.Fatalf("second frame %v %v", request, err)
	}
	if s.try(t.Context(), m, "GetAttr", mountPayload{raw: []byte{30}}) != nil {
		t.Fatal("busy connection reused")
	}
	cancel()
	if <-firstDone != nil {
		t.Fatal("canceled read returned a reply")
	}
	if _, err := other.Write([]byte{0, 0, 0, 1, 42}); err != nil {
		t.Fatal(err)
	}
	res := <-secondDone
	if res == nil {
		t.Fatal("unrelated read canceled")
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Equal(got, []byte{42}) {
		t.Fatalf("reply %v: %v", got, err)
	}
}

func TestDJFSReadStreamUpgradeBackoff(t *testing.T) {
	var attempts atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(out, "stream draining", http.StatusConflict)
	}))
	defer site.Close()
	m := recoveringClient(t, site.URL)
	s := newMountReadStream(2)
	defer s.close()
	if s.try(t.Context(), m, "Lookup", mountPayload{raw: []byte{1}}) != nil || s.retry.After(time.Now().Add(2*time.Second)) {
		t.Fatal("temporary upgrade conflict should retry promptly")
	}
	s.retry = time.Now().Add(time.Minute)
	if s.try(t.Context(), m, "Lookup", mountPayload{raw: []byte{1}}) != nil || attempts.Load() != 1 {
		t.Fatal("unexpected extra handshake during backoff")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	s.extra[0].conn = conn
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	go func() {
		defer peer.Close()
		var request [6]byte
		if _, err := io.ReadFull(peer, request[:]); err == nil {
			_, _ = peer.Write([]byte{0, 0, 0, 1, 42})
		}
	}()
	reply := s.try(t.Context(), m, "GetAttr", mountPayload{raw: []byte{1}})
	if reply == nil {
		t.Fatal("healthy second stream ignored during primary backoff")
	}
	defer reply.Body.Close()
	b, err := io.ReadAll(reply.Body)
	if err != nil || !bytes.Equal(b, []byte{42}) || attempts.Load() != 1 {
		t.Fatalf("unexpected reply %v, %v", b, err)
	}
}

// The decoder owns the reply past the point that the socket becomes idle.
func TestDJFSReadStreamOutstandingBodies(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	s := &mountReadStream{conn: client, extended: true}
	sizes := []int{512, 513, 1, maxReadFrame, readReplyLimit("GetXattr")}
	go func() {
		for i, n := range sizes {
			var req [6]byte
			if _, err := io.ReadFull(server, req[:]); err != nil {
				return
			}
			data := bytes.Repeat([]byte{byte(i + 1)}, n+4)
			binary.BigEndian.PutUint32(data[:4], uint32(n))
			if _, err := server.Write(data); err != nil {
				return
			}
		}
	}()
	var pending []io.ReadCloser
	for i := range sizes {
		res := s.try(t.Context(), nil, "GetXattr", mountPayload{raw: []byte{byte(i)}})
		if res == nil {
			t.Fatalf("no reply for request %d", i)
		}
		pending = append(pending, res.Body)
	}
	for i := len(pending) - 1; i >= 0; i-- {
		b, err := io.ReadAll(pending[i])
		_ = pending[i].Close()
		if err != nil || !bytes.Equal(b, bytes.Repeat([]byte{byte(i + 1)}, sizes[i])) {
			t.Fatalf("reply %d changed: %v (%d bytes)", i, err, len(b))
		}
	}
}
