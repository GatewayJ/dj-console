package console

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"juicefs-console/internal/filesystem"
)

// The registry tracks in-progress handshakes and worker monitors until this
// Console instance releases the mount directory lock.
type mountRegistry struct {
	metrics  mountMetrics
	sessions sync.Map
	pending  sync.Map
	mu       sync.Mutex
	stopping bool
	workers  sync.WaitGroup
}

func (r *mountRegistry) track() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return false
	}
	r.workers.Add(1)
	return true
}

func (r *mountRegistry) wait() {
	r.mu.Lock()
	r.stopping = true
	r.mu.Unlock()
	r.workers.Wait()
}

// Connection updates and destruction use the same mutex to invalidate sessions.
// Recheck the registration after contacting PostgreSQL and starting the worker.
func (s *server) publishMount(id string, m *mountSession, profile filesystem.Profile) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.lookupLocked(profile.Name)
	if err != nil || !current.Equal(profile) || m.process.Err() != nil {
		return false
	}
	s.mounts.sessions.Store(id, m)
	return true
}

func (m *mountSession) acquire() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.closed || m.process.Err() != nil {
		return false
	}
	m.inFlight++
	return true
}

func (m *mountSession) release() {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.inFlight--
	m.lastUsed = time.Now()
}

func (m *mountSession) expire(now time.Time) bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.closed || m.inFlight != 0 || now.Sub(m.lastUsed) <= 90*time.Second {
		return false
	}
	m.closed = true
	m.stop()
	return true
}

func (m *mountSession) close() {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if !m.closed {
		m.closed = true
		for _, cancel := range m.streamCancel {
			if cancel != nil {
				cancel()
			}
		}
		m.stop()
	}
}

// A single reader needs one connection. Bound additional connections across
// mounts as well as within a single mount. Saturated readers use ordinary RPC.
const maxReadStreams = 16

var extraReadStreams = make(chan struct{}, 256)

type readStreamWriter struct {
	http.ResponseWriter
	ctx context.Context
}

// A read stream ends when either peer goes away. Expose net.Conn without
// CloseWrite so ReverseProxy finishes on worker EOF, even for an idle client.
type readStreamConn struct {
	net.Conn
	stop func() bool
}

func (c readStreamConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func (w readStreamWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	// ReverseProxy cancels the backend. A stalled TLS reader can also leave
	// the proxy blocked writing to the hijacked frontend after shutdown.
	stop := context.AfterFunc(w.ctx, func() { _ = conn.Close() })
	return readStreamConn{conn, stop}, rw, nil
}

// The usual mount token check and acquisition have already run. The upgraded
// connection is bound to this one session and is closed on revoke or detach.
func (m *mountSession) proxyReadStream(w http.ResponseWriter, r *http.Request) {
	if !m.shared || r.ProtoMajor != 1 || r.ContentLength != 0 ||
		!strings.EqualFold(r.Header.Get("Upgrade"), "djfs-read-v1") ||
		!strings.EqualFold(r.Header.Get("Connection"), "Upgrade") {
		http.Error(w, "read stream unavailable", http.StatusBadRequest)
		return
	}
	slot := 0
	if value := r.Header.Get("X-Djfs-Read-Slot"); value != "" {
		var err error
		slot, err = strconv.Atoi(value)
		if err != nil || slot < 0 || slot >= maxReadStreams {
			http.Error(w, "invalid read stream slot", http.StatusBadRequest)
			return
		}
	}
	if slot != 0 {
		select {
		case extraReadStreams <- struct{}{}:
			defer func() { <-extraReadStreams }()
		default:
			http.Error(w, "read stream limit reached", http.StatusTooManyRequests)
			return
		}
	}
	m.stateMu.Lock()
	if m.closed || m.streamCancel[slot] != nil || m.process.Err() != nil {
		m.stateMu.Unlock()
		http.Error(w, "read stream unavailable", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	m.streamCancel[slot] = cancel
	m.stateMu.Unlock()
	detach := context.AfterFunc(m.process, cancel)
	defer func() {
		detach()
		cancel()
		m.stateMu.Lock()
		m.streamCancel[slot] = nil
		m.stateMu.Unlock()
	}()
	m.proxy.ServeHTTP(readStreamWriter{w, ctx}, r.WithContext(ctx))
}
