package meta

import "sync"

const deleteQueuePerWorker = 10240

// Preserve the native concurrency and backlog limits without reserving
// MaxDeletes goroutines and a full slice channel per idle mount.
// The owning baseMeta's dSliceMu protects all fields.
type mountDeleteQueue struct {
	space   *sync.Cond
	active  int
	pending []Slice
}

func (m *baseMeta) queueMountDelete(s Slice) {
	m.dSliceMu.Lock()
	defer m.dSliceMu.Unlock()
	if m.sessCtx.Canceled() {
		return
	}
	if m.mountDeletes == nil {
		m.mountDeletes = &mountDeleteQueue{space: sync.NewCond(&m.dSliceMu)}
	}
	q := m.mountDeletes
	// Compare by division because MaxDeletes comes from the client and the
	// product with the native queue length may exceed the range of an int.
	for len(q.pending)/deleteQueuePerWorker >= m.conf.MaxDeletes {
		q.space.Wait()
		if m.sessCtx.Canceled() {
			return
		}
	}
	if q.active < m.conf.MaxDeletes {
		q.active++
		m.sessWG.Go(func() { q.run(m, s) })
	} else {
		q.pending = append(q.pending, s)
	}
}

func (q *mountDeleteQueue) run(m *baseMeta, s Slice) {
	for {
		if !m.sessCtx.Canceled() {
			m.deleteSlice_(s.Id, s.Size)
		}
		m.dSliceMu.Lock()
		if len(q.pending) == 0 || m.sessCtx.Canceled() {
			q.active--
			m.dSliceMu.Unlock()
			return
		}
		s, q.pending = q.pending[0], q.pending[1:]
		if len(q.pending) == 0 {
			q.pending = nil
		}
		q.space.Signal()
		m.dSliceMu.Unlock()
	}
}

func (m *baseMeta) stopMountDeletes() {
	m.dSliceMu.Lock()
	defer m.dSliceMu.Unlock()
	if q := m.mountDeletes; q != nil {
		q.pending = nil
		q.space.Broadcast()
		m.mountDeletes = nil
	}
}
