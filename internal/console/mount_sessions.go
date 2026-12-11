package console

import (
	"sync"
	"time"

	"juicefs-console/internal/filesystem"
)

// The registry tracks in-progress handshakes and worker monitors until this
// Console instance releases the mount directory lock.
type mountRegistry struct {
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
	if err != nil || current != profile || m.process.Err() != nil {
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
		m.stop()
	}
}
