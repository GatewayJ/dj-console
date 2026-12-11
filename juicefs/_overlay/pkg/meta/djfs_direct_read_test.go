package meta

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDJFSDirectReadNegotiation(t *testing.T) {
	t.Setenv("DJFS_LOCAL_READ", "0")
	for _, mode := range []string{"direct", "disabled", "old-server", "old-client", "blocked", "fake", "untrusted", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("DJFS_DIRECT_READ", "1")
			if mode == "disabled" {
				t.Setenv("DJFS_DIRECT_READ", "0")
			}
			_, h := readServerFixture(t, &inspectNative{})
			h.w.activity.volume = &operationSet{started: time.Now()}
			d := &directReads{}
			var calls atomic.Int32
			var credential atomic.Value
			peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("X-Djfs-Worker-Key") != "" || r.Header.Get("Authorization") == "Bearer test-token" {
					t.Error("leaked mount credential")
				}
				credential.Store(r.Header.Get("Authorization"))
				if mode == "fake" {
					conn, _, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					_ = writeReadUpgrade(conn, directReadHeader+": invalid\r\n")
					_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
					var b [1]byte
					if n, _ := conn.Read(b[:]); n != 0 {
						t.Error("sent metadata to an unrelated service")
					}
					return
				}
				d.ServeHTTP(w, r)
			}))
			defer peer.Close()
			_, d.port, _ = net.SplitHostPort(peer.Listener.Addr().String())
			if mode == "blocked" {
				peer.Close()
			}
			if mode != "old-server" {
				h.direct = d
			}
			done := make(chan struct{})
			var upgrades atomic.Int32
			site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/original/read-stream" || r.Header.Get("Authorization") != "Bearer test-token" || upgrades.Add(1) != 1 {
					t.Errorf("unexpected HTTP fallback %q", r.URL.Path)
					http.Error(w, "unexpected request", 400)
					return
				}
				defer close(done)
				if mode == "old-client" {
					r.Header.Del(directReadHeader)
				}
				r.URL.Path = "/read-stream"
				r.Header.Set("X-Djfs-Worker-Key", "stream-key")
				h.ServeHTTP(w, r)
			}))
			defer site.Close()
			m := recoveringClient(t, site.URL)
			m.client = site.Client()
			if mode == "untrusted" {
				// Both test servers use Go's fixture certificate. Reject only the
				// second handshake, as with an untrusted listener certificate.
				var handshakes atomic.Int32
				m.client.Transport.(*http.Transport).TLSClientConfig.VerifyConnection = func(_ tls.ConnectionState) error {
					if handshakes.Add(1) > 1 {
						return errors.New("untrusted listener")
					}
					return nil
				}
			}
			m.reads = newMountReadStream(1)
			defer m.reads.close()
			ctx := WrapContext(t.Context())
			defer ctx.Cancel()
			for range 3 {
				var total, avail, used, free uint64
				if st := m.StatFS(ctx, 1, &total, &avail, &used, &free); st != 0 || total != 100 || avail != 40 || used != 6 || free != 14 {
					t.Fatalf("StatFS: %v, %d %d %d %d", st, total, avail, used, free)
				}
			}
			data, ok := m.reads.conn.(*directReadConn)
			counts := &h.w.activity
			if counts.calls.Load() != 3 || counts.failures.Load() != 0 || (counts.direct.Load() == 1) != ok || (counts.proxy.Load() == 1) == ok {
				t.Fatal("read traffic attributed to the wrong channel")
			}
			want := mode == "direct" || mode == "revoked"
			if ok != want || (calls.Load() == 1) != (want || mode == "fake") {
				t.Fatalf("unexpected peer %T, calls %d", m.reads.conn, calls.Load())
			}
			if ok {
				assertReadRejected(t, peer, credential.Load().(string), directReadPath, http.StatusUnauthorized)
				if mode == "revoked" {
					h.w.endOperations()
				} else {
					_ = data.control.Close()
				}
				eof := make(chan error, 1)
				go func() { var b [1]byte; _, err := data.Read(b[:]); eof <- err }()
				select {
				case err := <-eof:
					if err == nil {
						t.Fatal("data survived control termination")
					}
				case <-time.After(3 * time.Second):
					t.Fatal("data still connected")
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
				t.Fatal("control handler leaked")
			}
			d.pending.Range(func(_, _ any) bool { t.Error("ticket survived upgrade"); return false })
		})
	}
}

func assertReadRejected(t *testing.T, peer *httptest.Server, credential, path string, status int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, peer.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", credential)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", readProtocol)
	res, err := peer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != status {
		t.Fatalf("unexpected status %d for %s", res.StatusCode, path)
	}
}

func TestDJFSDirectReadAbandoned(t *testing.T) {
	d := &directReads{}
	site := httptest.NewTLSServer(d)
	defer site.Close()
	assertReadRejected(t, site, "Bearer stream-key", "/workers", http.StatusBadRequest)
	assertReadRejected(t, site, "Bearer test-token", directReadPath, http.StatusUnauthorized)
	for _, choice := range []byte{0, 2} {
		control, peer := net.Pipe()
		defer control.Close()
		defer peer.Close()
		_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := d.accept(ctx, cancel, control, bufio.NewReader(control)); done <- err }()
		if _, err := peer.Write([]byte{0}); err != nil {
			t.Fatal(err)
		}
		var ticket directTicket
		if _, err := io.ReadFull(peer, ticket[:]); err != nil {
			t.Fatal(err)
		}
		if _, err := peer.Write([]byte{choice}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; (err == nil) != (choice == 0) {
			t.Fatalf("choice %d: %v", choice, err)
		}
		assertReadRejected(t, site, "Bearer "+ticket.key(), directReadPath, http.StatusUnauthorized)
	}
}

func TestDJFSDirectReadProofBoundToConnection(t *testing.T) {
	ticket := directTicket{7}
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(directReadHeader, ticket.proof(r.TLS))
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer site.Close()
	var first string
	for range 2 {
		res, err := site.Client().Get(site.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if !ticket.valid(res) {
			t.Fatal("rejected the matching TLS proof")
		}
		if first == "" {
			first = res.Header.Get(directReadHeader)
			continue
		}
		res.Header.Set(directReadHeader, first)
		if ticket.valid(res) {
			t.Fatal("accepted a proof from another TLS connection")
		}
	}
}
