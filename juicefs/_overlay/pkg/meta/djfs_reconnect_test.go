package meta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/vmihailenco/msgpack/v5"
)

func recoveringClient(t *testing.T, base string) *rpcMeta {
	t.Helper()
	ctx, terminate := context.WithCancelCause(t.Context())
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	t.Cleanup(transport.CloseIdleConnections)
	t.Cleanup(func() { terminate(context.Canceled) })
	return &rpcMeta{ctx: ctx, cancel: func() { terminate(context.Canceled) }, terminate: terminate,
		id: "original/", token: "test-token", endpoint: base + "/",
		client: &http.Client{Transport: transport}}
}

func TestDJFSCallDuringConsoleDowntime(t *testing.T) {
	// Reserve the Console address and close the listener before the modifying
	// call. The failed dial proves that the worker could not have executed it.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	m := recoveringClient(t, "http://"+address)
	var allocated uint64
	result := make(chan syscall.Errno, 1)
	go func() { result <- m.NewSlice(Background(), &allocated) }()
	deadline := time.After(3 * time.Second)
	for m.reconnect(false) == nil {
		select {
		case st := <-result:
			t.Fatalf("allocation returned during Console downtime: %v", st)
		case <-deadline:
			t.Fatal("client did not wait for the original worker")
		case <-time.After(time.Millisecond):
		}
	}
	ctx := WrapContext(t.Context())
	ctx.Cancel()
	if st := m.GetAttr(ctx, 1, &Attr{}); st != syscall.EINTR {
		t.Fatalf("canceled read waiting for recovery returned %v", st)
	}

	var probes, allocations atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(out, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/original/recover":
			probes.Add(1)
			_ = json.NewEncoder(out).Encode(map[string]string{"ID": "original"})
		case "/original/NewSlice":
			allocations.Add(1)
			_ = msgpack.NewEncoder(out).Encode(responseNewSlice{ArgId: rpcPointer[uint64]{true, 765}})
		default:
			t.Errorf("unexpected recovery path %q", r.URL.Path)
			http.NotFound(out, r)
		}
	}))
	server.Listener.Close()
	server.Listener, err = net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	server.Start()
	defer server.Close()
	select {
	case st := <-result:
		if st != 0 || allocated != 765 || allocations.Load() != 1 || probes.Load() != 1 {
			t.Fatalf("status=%v id=%d allocations=%d probes=%d", st, allocated, allocations.Load(), probes.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("allocation did not complete after the Console returned")
	}
}

func TestDJFSAmbiguousMutationIsNotReplayed(t *testing.T) {
	for _, status := range []int{200, 502, 503} {
		var allocations atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/original/recover":
				_ = json.NewEncoder(out).Encode(map[string]string{"ID": "original"})
			case "/original/NewSlice":
				allocations.Add(1) // Worker already committed the mutation.
				if status == 200 {
					out.Header().Set("Content-Length", "64")
					out.WriteHeader(200)
					_, _ = out.Write([]byte{0x81})
				} else {
					http.Error(out, "unknown outcome", status)
				}
			case "/original/GetAttr":
				_ = msgpack.NewEncoder(out).Encode(responseGetAttr{ArgAttr: rpcPointer[Attr]{true, Attr{Length: 89}}})
			default:
				http.NotFound(out, r)
			}
		}))
		m := recoveringClient(t, server.URL)
		var id uint64
		if st := m.NewSlice(Background(), &id); st != syscall.EIO {
			t.Fatalf("HTTP %d returned %v", status, st)
		}
		var attr Attr
		if st := m.GetAttr(Background(), 8, &attr); st != 0 || attr.Length != 89 || allocations.Load() != 1 {
			t.Fatalf("after HTTP %d: status=%v length=%d allocations=%d", status, st, attr.Length, allocations.Load())
		}
		server.Close()
	}
}

func TestDJFSRecoveryOfReadEventsAndSTS(t *testing.T) {
	var reads, polls, issues, writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(out, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/original/recover":
			_ = json.NewEncoder(out).Encode(map[string]string{"ID": "original"})
		case "/original/GetAttr":
			if reads.Add(1) == 1 {
				out.Header().Set("Content-Length", "80")
				_, _ = out.Write([]byte{0x81})
				return
			}
			_ = msgpack.NewEncoder(out).Encode(responseGetAttr{ArgAttr: rpcPointer[Attr]{true, Attr{Length: 51}}})
		case "/original/NextEvent":
			n := polls.Add(1)
			if got := r.Header.Get("X-Djfs-RPC-Retries"); (n == 1 && got != "1") || (n == 2 && got != "2") {
				t.Errorf("retry count at event poll %d: %q", n, got)
			}
			if n == 1 {
				http.Error(out, "Console restart", http.StatusBadGateway)
				return
			}
			dec := msgpack.NewDecoder(r.Body)
			var cursor uint64
			if dec.Decode(&caller{}) != nil || dec.Decode(&cursor) != nil || cursor != 17 {
				http.Error(out, "unexpected cursor", 400)
				return
			}
			_ = msgpack.NewEncoder(out).Encode(event{ID: 18, Kind: "reload"})
		case "/original/sts":
			if r.URL.Query().Get("shard") != "2" {
				http.Error(out, "invalid shard", 400)
				return
			}
			if issues.Add(1) == 1 {
				http.Error(out, "Console restart", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(out).Encode(aws.Credentials{AccessKeyID: "new", SecretAccessKey: "secret", SessionToken: "temporary", Expires: time.Now().Add(time.Hour)})
		case "/original/NewSlice":
			if writes.Add(1) == 1 {
				out.Header().Set("X-Djfs-Unsent", "1")
				http.Error(out, "pre-dispatch restart", 503)
				return
			}
			_ = msgpack.NewEncoder(out).Encode(responseNewSlice{ArgId: rpcPointer[uint64]{true, 76}})
		default:
			http.NotFound(out, r)
		}
	}))
	defer server.Close()
	m := recoveringClient(t, server.URL)
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	var attr Attr
	if st := m.GetAttr(ctx, 8, &attr); st != 0 || attr.Length != 51 || reads.Load() != 2 {
		t.Fatalf("retry of truncated read: status=%v length=%d calls=%d", st, attr.Length, reads.Load())
	}
	var ev event
	if err := m.call(ctx, "NextEvent", uint64(17), &ev); err != nil || ev.ID != 18 || polls.Load() != 2 {
		t.Fatalf("event recovery: %v, cursor=%d calls=%d", err, ev.ID, polls.Load())
	}
	cache := m.S3CredentialsForShard(2)
	if c, err := cache.Retrieve(ctx); err != nil || c.AccessKeyID != "new" || issues.Load() != 2 {
		t.Fatalf("STS recovery failed: %v, calls=%d", err, issues.Load())
	}
	var id uint64
	if st := m.NewSlice(ctx, &id); st != 0 || id != 76 || writes.Load() != 2 {
		t.Fatalf("pre-dispatch refusal: %v, id=%d calls=%d", st, id, writes.Load())
	}
}

func TestDJFSRecoveryRequiresOriginalWorker(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   syscall.Errno
	}{{200, syscall.ESTALE}, {410, syscall.ESTALE}, {401, syscall.EACCES}} {
		var operations atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/original/GetAttr":
				operations.Add(1)
				http.Error(out, "Console restart", 503)
			case "/original/recover":
				out.WriteHeader(tc.status)
				if tc.status == 200 {
					_ = json.NewEncoder(out).Encode(map[string]string{"ID": "different-worker"})
				}
			default:
				t.Errorf("unexpected mount request %q", r.URL.Path)
				http.NotFound(out, r)
			}
		}))
		m := recoveringClient(t, server.URL)
		for range 2 {
			if st := m.GetAttr(Background(), 1, &Attr{}); st != tc.want {
				t.Fatalf("recovery status %d returned %v, want %v", tc.status, st, tc.want)
			}
		}
		if operations.Load() != 1 {
			t.Fatal("executed metadata on a replacement session")
		}
		server.Close()
	}
}

func TestDJFSHandoffOpenDuringRecovery(t *testing.T) {
	var calls atomic.Int32
	var first atomic.Pointer[[]byte]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := calls.Add(1)
		body, err := io.ReadAll(r.Body)
		var hello struct {
			Config    *Config
			ResumeKey string
		}
		if err != nil || json.Unmarshal(body, &hello) != nil || hello.ResumeKey == "" ||
			hello.Config == nil || hello.Config.Sid != 123 || r.Header.Get("Authorization") != "Bearer test-token" || r.URL.Path != "/open" {
			t.Error("handoff did not specify the authenticated original SID and resume key")
			http.Error(w, "invalid", 400)
			return
		}
		if i == 1 {
			first.Store(&body)
		} else if !bytes.Equal(*first.Load(), body) {
			t.Error("handoff changed identity or configuration between attempts")
		}
		switch i {
		case 1, 2:
			w.Header().Set("X-Djfs-Unsent", "1")
			http.Error(w, "restoring original worker", http.StatusServiceUnavailable)
		case 3:
			// The worker accepted this key, but the reply was interrupted.
			w.Header().Set("Content-Length", "300")
			_, _ = w.Write([]byte(`{"Resumed":`))
		default:
			_ = json.NewEncoder(w).Encode(mountHandshake{ID: "original", Resumed: true, Format: Format{UUID: "saved-volume"}})
		}
	}))
	defer server.Close()
	m := recoveringClient(t, server.URL)
	m.id = ""
	m.conf = DefaultConf()
	m.conf.Sid = 123
	// The first connection attempt occurs before the listener returns.
	transport := m.client.Transport.(*http.Transport)
	dial := transport.DialContext
	var dials atomic.Int32
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if dials.Add(1) == 1 {
			return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
		}
		return dial(ctx, network, address)
	}
	reply, err := m.openHandshake(t.Context())
	if err != nil || reply.ID != "original" || !reply.Resumed || calls.Load() != 4 {
		t.Fatalf("handoff returned %+v, err=%v, calls=%d", reply, err, calls.Load())
	}
}

func TestDJFSOpenRetryBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sid    uint64
		status int
	}{
		{"new mount", 0, 503},
		{"expired session", 123, 410},
		{"claimed by another client", 123, 409},
		{"different session", 123, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.status == 200 {
					_ = json.NewEncoder(w).Encode(mountHandshake{ID: "new", Format: Format{UUID: "volume"}})
					return
				}
				w.Header().Set("X-Djfs-Unsent", "1")
				http.Error(w, "unavailable", tc.status)
			}))
			defer server.Close()
			m := recoveringClient(t, server.URL)
			m.id, m.conf = "", DefaultConf()
			m.conf.Sid = tc.sid
			if _, err := m.openHandshake(t.Context()); err == nil || calls.Load() != 1 {
				t.Fatalf("handshake err=%v, calls=%d", err, calls.Load())
			}
		})
	}
}

func TestDJFSHandoffOpenCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "restoring", 503)
	}))
	defer server.Close()
	m := recoveringClient(t, server.URL)
	m.id, m.conf = "", DefaultConf()
	m.conf.Sid = 123
	ctx, cancel := context.WithTimeout(t.Context(), 220*time.Millisecond)
	defer cancel()
	if _, err := m.openHandshake(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("handoff ignored parent deadline: %v", err)
	}
}

func TestDJFSShutdownWaitsForReplyAfterEventPollEnds(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadGateway} {
		started := make(chan struct{})
		finish := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/original/Shutdown":
				close(started)
				<-finish
				w.WriteHeader(status)
				writeValue(w, true)
			case "/original/NextEvent":
				http.Error(w, "closed", http.StatusGone)
			default:
				t.Errorf("unexpected path %q", r.URL.Path)
				http.NotFound(w, r)
			}
		}))
		m := recoveringClient(t, server.URL)
		done := make(chan error, 1)
		go func() { done <- m.Shutdown() }()
		<-started
		var ev event
		pollErr := m.call(t.Context(), "NextEvent", uint64(0), &ev)
		close(finish)
		err := <-done
		server.Close()
		if !terminalMountError(pollErr) {
			t.Fatalf("poll: %v", pollErr)
		}
		var reply rpcHTTPError
		if status == http.StatusOK && err != nil || status != http.StatusOK && (!errors.As(err, &reply) || reply.status != status) {
			t.Fatalf("Shutdown status %d: %v", status, err)
		}
	}
}

type interruptibleMountCall struct {
	Context
	interrupt <-chan struct{}
}

func (c interruptibleMountCall) RPCInterrupt() (context.Context, <-chan struct{}) {
	return c.Context, c.interrupt
}

func TestDJFSFUSEReadInterrupt(t *testing.T) {
	for _, source := range []string{"fuse", "session"} {
		t.Run(source, func(t *testing.T) {
			received := make(chan struct{})
			site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				close(received)
				select {
				case <-r.Context().Done():
				case <-t.Context().Done():
				}
			}))
			defer site.Close()
			m := recoveringClient(t, site.URL)
			defer m.cancel()
			parent, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			interrupt := make(chan struct{})
			ctx := interruptibleMountCall{WrapContext(parent), interrupt}
			defer ctx.Cancel()
			result := make(chan syscall.Errno, 1)
			go func() { result <- m.GetAttr(ctx, 123, &Attr{}) }()
			select {
			case <-received:
			case <-parent.Done():
				t.Fatal("no request")
			}
			if source == "fuse" {
				close(interrupt)
			} else {
				m.cancel()
			}
			select {
			case st := <-result:
				if st != syscall.EINTR {
					t.Fatalf("canceled read returned %v", st)
				}
			case <-parent.Done():
				t.Fatal("cancellation did not interrupt the read")
			}
		})
	}
}
