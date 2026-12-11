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

// The lease belongs to the native session. Only a request from an attached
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

func (l *workerLease) track(ctx context.Context) (func(), bool) {
	if !l.begin() {
		return nil, false
	}
	// The stop function returns true exactly once if the caller wins
	// the race with cancellation. Otherwise the callback owns the release.
	detach := context.AfterFunc(ctx, l.end)
	return func() {
		if detach() {
			l.end()
		}
	}, true
}

func (l *workerLease) watch(ctx context.Context, stop context.CancelFunc) {
	for {
		l.mu.Lock()
		now := time.Now()
		expired := l.expiredLocked(now)
		wait := l.deadline.Sub(now)
		if l.requests > 0 {
			wait = l.idle
		}
		l.mu.Unlock()
		if expired {
			stop()
			return
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

type mountWorkerHandler struct {
	w      *worker
	lease  *workerLease
	direct *directReads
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
	if r.URL.Path == "/read-stream" {
		h.serveReadStream(out, r)
		return
	}
	if r.URL.Path == "/worker-state" {
		// HEAD keeps the Console attachment alive and PATCH can refresh STS
		// for final object callbacks until CloseSession finishes.
		if w.closing.Load() && r.Method == http.MethodGet {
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
	release, ok := h.lease.track(r.Context())
	if !ok {
		http.Error(out, "worker closed", http.StatusGone)
		return
	}
	defer release()
	if r.URL.Path == "/NextEvent" {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		releasePoll := context.AfterFunc(w.ctx, cancel)
		defer releasePoll()
		r = r.WithContext(ctx)
	}
	w.ServeHTTP(out, r)
}

func (h mountWorkerHandler) describe(out http.ResponseWriter) {
	w := h.w
	w.sessionMu.RLock()
	defer w.sessionMu.RUnlock()
	if w.ctx.Err() != nil || w.closing.Load() {
		http.Error(out, "worker closed", http.StatusGone)
		return
	}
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
	return w.closeNativeSessionLocked()
}

func (w *worker) closeNativeSessionLocked() error {
	w.closeDirectories()
	if w.started {
		// Revocation and the lease watcher can both reach this path.
		// The caller must observe the original close result in either order.
		w.closeErr = w.native.CloseSession()
		w.started = false
	}
	return w.closeErr
}
