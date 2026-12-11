package meta

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"
)

const mountWorkerIdle = 90 * time.Second

// The lease belongs to the native process. Only a request from an attached
// client extends it. A dropped proxy connection releases its active request
// even when an underlying database operation takes longer to return.
type workerLease struct {
	mu       sync.Mutex
	requests int
	deadline time.Time
	idle     time.Duration
	closed   bool
}

func newWorkerLease(idle time.Duration) *workerLease {
	return &workerLease{idle: idle, deadline: time.Now().Add(idle)}
}

func (l *workerLease) expiredLocked(now time.Time) bool {
	if l.requests == 0 && !now.Before(l.deadline) {
		l.closed = true
	}
	return l.closed
}
func (l *workerLease) expired() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.expiredLocked(time.Now())
}
func (l *workerLease) begin() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.expiredLocked(time.Now()) {
		return false
	}
	l.requests++
	return true
}
func (l *workerLease) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests--
	if l.requests == 0 {
		l.deadline = time.Now().Add(l.idle)
	}
}

func (l *workerLease) watch(ctx context.Context, stop context.CancelFunc) {
	ticker := time.NewTicker(min(l.idle, time.Second))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if l.expired() {
				stop()
				return
			}
		}
	}
}

type mountWorkerHandler struct {
	w     *worker
	lease *workerLease
}

func (h mountWorkerHandler) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	w := h.w
	if subtle.ConstantTimeCompare([]byte(w.init.WorkerKey), []byte(r.Header.Get("X-Djfs-Worker-Key"))) != 1 {
		http.Error(out, "invalid worker credential", http.StatusUnauthorized)
		return
	}
	if w.ctx.Err() != nil || h.lease.expired() {
		http.Error(out, "worker closed", http.StatusGone)
		return
	}
	if r.URL.Path == "/worker-state" {
		if w.closing.Load() && r.Method != http.MethodDelete {
			http.Error(out, "worker closed", http.StatusGone)
			return
		}
		switch r.Method {
		case http.MethodDelete:
			w.closing.Store(true)
			w.stop()
			if err := w.closeNativeSession(); err != nil {
				http.Error(out, "could not close native session", http.StatusBadGateway)
				return
			}
			out.WriteHeader(http.StatusNoContent)
			return
		case http.MethodHead:
			out.WriteHeader(http.StatusNoContent)
			return
		case http.MethodGet:
			h.describe(out)
			return
		case http.MethodPatch:
			if !h.lease.begin() {
				http.Error(out, "worker closed", http.StatusGone)
				return
			}
			h.lease.end()
			out.WriteHeader(http.StatusNoContent)
			return
		default:
			http.Error(out, "invalid worker method", http.StatusMethodNotAllowed)
			return
		}
	}
	if !h.lease.begin() {
		http.Error(out, "worker closed", http.StatusGone)
		return
	}
	release := sync.OnceFunc(h.lease.end)
	detach := context.AfterFunc(r.Context(), release)
	defer func() { detach(); release() }()
	w.ServeHTTP(out, r)
}

func (h mountWorkerHandler) describe(out http.ResponseWriter) {
	w := h.w
	w.sessionMu.RLock()
	defer w.sessionMu.RUnlock()
	f, err := w.native.getBase().loadFormat(false)
	if errors.Is(err, ErrNotFormatted) || (err == nil && !w.matchesFormat(f)) {
		w.stop()
		http.Error(out, "volume binding changed", http.StatusGone)
		return
	}
	if err != nil {
		http.Error(out, "volume format unavailable", http.StatusServiceUnavailable)
		return
	}
	public, err := w.publicFormat(f)
	if err != nil {
		http.Error(out, "cannot prepare mount format", http.StatusServiceUnavailable)
		return
	}
	out.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(out).Encode(struct {
		Protocol int
		Bucket   string
		Format   *Format
		Handoff  uint64
	}{1, f.Bucket, public, w.handoff})
}

func (w *worker) closeNativeSession() error {
	w.sessionMu.Lock()
	defer w.sessionMu.Unlock()
	if !w.started {
		return nil
	}
	err := w.native.CloseSession()
	w.started = false
	return err
}
