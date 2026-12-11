//go:build linux

package meta

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestDJFSLocalReadNegotiation(t *testing.T) {
	for _, mode := range []string{"local", "disabled", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("DJFS_LOCAL_READ", "1")
			if mode == "disabled" {
				t.Setenv("DJFS_LOCAL_READ", "0")
			}
			_, handler := readServerFixture(t, &inspectNative{})
			handler.w.activity.volume = &operationSet{started: time.Now()}
			var upgrades atomic.Int32
			done := make(chan struct{})
			site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/original/read-stream" || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Errorf("unexpected HTTP fallback %v", r.URL.Path)
					http.Error(w, "bad request", 400)
					return
				}
				if (r.Header.Get(localReadHeader) == "") != (mode == "disabled") {
					t.Errorf("unexpected local read offer for %s", mode)
				}
				if mode == "legacy" {
					r.Header.Del(localReadHeader)
				}
				r.URL.Path = "/read-stream"
				r.Header.Set("X-Djfs-Worker-Key", "stream-key")
				if upgrades.Add(1) == 1 {
					defer close(done)
				}
				handler.ServeHTTP(w, r)
			}))
			defer site.Close()
			m := recoveringClient(t, site.URL)
			m.client = site.Client()
			m.reads = newMountReadStream(1)
			defer m.reads.close()
			ctx := WrapContext(t.Context())
			defer ctx.Cancel()
			for range 3 {
				var total, avail, used, free uint64
				if st := m.StatFS(ctx, 1, &total, &avail, &used, &free); st != 0 || total != 100 || avail != 40 || used != 6 || free != 14 {
					t.Fatalf("StatFS returned %v, %v %v %v %v", st, total, avail, used, free)
				}
			}
			if upgrades.Load() != 1 {
				t.Fatalf("upgrades: %d", upgrades.Load())
			}
			local, ok := m.reads.conn.(*localReadConn)
			counts := &handler.w.activity
			if counts.calls.Load() != 3 || counts.failures.Load() != 0 || (counts.local.Load() == 1) != ok || (counts.proxy.Load() == 1) == ok {
				t.Fatal("read traffic attributed to the wrong channel")
			}
			if ok != (mode == "local") {
				t.Fatalf("unexpected transport for %s: %T", mode, m.reads.conn)
			}
			if ok {
				// EOF on the original Console upgrade must invalidate a live local socket.
				_ = local.control.Close()
				_ = local.SetReadDeadline(time.Now().Add(3 * time.Second))
				var b [1]byte
				if _, err := local.Read(b[:]); err != io.EOF {
					t.Fatalf("data connection survived logout: %v", err)
				}
			} else {
				m.reads.close()
			}
			select {
			case <-done:
				if counts.local.Load()+counts.direct.Load()+counts.proxy.Load() != 0 {
					t.Fatal("closed read channel remained active")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("read handler still active")
			}
		})
	}
}

func TestDJFSLocalReadFallback(t *testing.T) {
	t.Setenv("DJFS_LOCAL_READ", "1")
	for _, endpoint := range []string{"https://192.0.2.1:4000", "https://example.test/", "http://127.0.0.1:4000"} {
		u, err := url.Parse(endpoint)
		if err != nil || offerLocalRead(u) {
			t.Fatalf("unexpected local offer for %s", endpoint)
		}
	}
	// Simulate peers in different network namespaces and an intermediary
	// stripping the response header. In both cases the first TLS frame survives.
	for _, decline := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		front, back := net.Pipe()
		defer front.Close()
		defer back.Close()
		_ = front.SetDeadline(time.Now().Add(3 * time.Second))
		done := make(chan error, 1)
		go func() {
			reader := bufio.NewReader(back)
			data, err := acceptLocalRead(ctx, cancel, back, reader)
			if err != nil || data != nil {
				done <- io.ErrUnexpectedEOF
				return
			}
			op, err := reader.ReadByte()
			if op != 1 {
				err = io.ErrUnexpectedEOF
			}
			done <- err
		}()
		if decline {
			_, _ = front.Write([]byte{0})
			var ticket localTicket
			if _, err := io.ReadFull(front, ticket[:]); err != nil {
				cancel()
				t.Fatal(err)
			}
			_, _ = front.Write([]byte{0})
		}
		_, _ = front.Write([]byte{1})
		err := <-done
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
}
