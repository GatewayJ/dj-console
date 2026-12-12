package meta

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

type event struct {
	ID     uint64
	Kind   string
	Slices []Slice
	Slice  uint64
	Size   uint32
	Tier   uint8
	Format *Format
}
type eventResult struct {
	ID uint64
	OK bool
}
type pendingEvent struct {
	event
	done chan bool
}

// Return the same event until the client advances its cursor. A poll that
// loses its HTTP response must not consume an operation on the worker.
type eventQueue struct {
	mu                                        sync.Mutex
	serial, legacyCursor, offered, generation uint64
	latestFormat                              *Format
	pending                                   []*pendingEvent
	changed                                   chan struct{}
}

func newEventQueue() eventQueue { return eventQueue{changed: make(chan struct{})} }

func (q *eventQueue) enqueue(ev event) *pendingEvent {
	q.mu.Lock()
	defer q.mu.Unlock()
	if ev.Kind == "reload" {
		q.latestFormat = ev.Format
		if n := len(q.pending); n > 0 {
			last := q.pending[n-1]
			if last.Kind == "reload" && last.ID > q.offered {
				last.Format = ev.Format
				return last
			}
		}
	}
	q.serial++
	ev.ID = q.serial
	pending := &pendingEvent{event: ev, done: make(chan bool, 1)}
	q.pending = append(q.pending, pending)
	close(q.changed)
	q.changed = make(chan struct{})
	return pending
}

func (q *eventQueue) finish(r eventResult) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, p := range q.pending {
		if p.ID == r.ID {
			copy(q.pending[i:], q.pending[i+1:])
			q.pending[len(q.pending)-1] = nil
			q.pending = q.pending[:len(q.pending)-1]
			p.done <- r.OK
			break
		}
	}
}
func (q *eventQueue) next(ctx context.Context, cursor uint64, legacy bool) event {
	q.mu.Lock()
	generation := q.generation
	for {
		if generation != q.generation || ctx.Err() != nil {
			q.mu.Unlock()
			return event{}
		}
		if legacy {
			cursor = q.legacyCursor
		}
		for _, p := range q.pending {
			if p.ID > cursor {
				if legacy {
					q.legacyCursor = p.ID
				}
				ev := p.event
				q.offered = max(ev.ID, q.offered)
				q.mu.Unlock()
				return ev
			}
		}
		changed := q.changed
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return event{}
		case <-changed:
		}
		q.mu.Lock()
	}
}

// A replacement client cannot tell whether the previous process finished an
// object callback whose acknowledgement was lost. Report that uncertainty to
// the native engine. The handshake supplies the current format to its successor.
func (q *eventQueue) handoff(current *Format) *Format {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.generation++
	keep := q.pending[:0]
	for _, p := range q.pending {
		if p.Kind == "reload" {
			continue
		}
		if p.ID <= q.offered {
			p.done <- false
		} else {
			keep = append(keep, p)
		}
	}
	clear(q.pending[len(keep):])
	q.pending = keep
	q.legacyCursor = 0
	close(q.changed)
	q.changed = make(chan struct{})
	if q.latestFormat != nil {
		return q.latestFormat
	}
	return current
}

func (q *eventQueue) serveNext(out http.ResponseWriter, r *http.Request) {
	var raw msgpack.RawMessage
	var cursor uint64
	if err := decode(r, &raw); err != nil {
		http.Error(out, "invalid event cursor", 400)
		return
	}
	// Older clients sent the MessagePack boolean true when polling.
	legacy := len(raw) == 1 && raw[0] == 0xc3
	if !legacy && msgpack.Unmarshal(raw, &cursor) != nil {
		http.Error(out, "invalid event cursor", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	writeValue(out, q.next(ctx, cursor, legacy))
}

func (w *worker) emit(ev event) error {
	p := w.events.enqueue(ev)
	select {
	case ok := <-p.done:
		if !ok {
			return errors.New("mount callback failed")
		}
		return nil
	case <-w.ctx.Done():
		w.events.finish(eventResult{p.ID, false})
		return w.ctx.Err()
	}
}

func (m *rpcMeta) events() {
	defer func() {
		var response rpcHTTPError
		if !m.closing.Load() && m.conf != nil && m.conf.MountPoint != "" &&
			errors.As(context.Cause(m.ctx), &response) && response.status == http.StatusGone {
			logger.Errorf("Mount session lost (ESTALE). Unmount and remount %q", m.conf.MountPoint)
		}
	}()
	var cursor uint64
	var formatApplied <-chan struct{}
	for m.ctx.Err() == nil {
		var ev event
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		err := m.call(ctx, "NextEvent", cursor, &ev)
		cancel()
		if err != nil {
			if terminalMountError(err) {
				m.cancel()
				return
			}
			select {
			case <-m.ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if ev.ID <= cursor {
			continue
		}
		cursor = ev.ID
		// A slow storage reconfiguration must keep polling to renew its mount
		// lease. Subsequent callbacks wait for the preceding format update.
		previousFormat := formatApplied
		var updated chan struct{}
		if ev.Kind == "reload" {
			updated = make(chan struct{})
			formatApplied = updated
		}
		go func() {
			if previousFormat != nil {
				select {
				case <-previousFormat:
				case <-m.ctx.Done():
					return
				}
			}
			ok := m.handleEvent(ev)
			if updated != nil {
				close(updated)
			}
			m.ackEvent(ev.ID, ok)
		}()
	}
}

func (m *rpcMeta) handleEvent(ev event) bool {
	m.mu.Lock()
	del, compact := m.callbacks[DeleteSlice], m.callbacks[CompactChunk]
	reload := append([]func(*Format){}, m.reload...)
	m.mu.Unlock()
	switch ev.Kind {
	case "delete":
		return del != nil && del(ev.Slice, ev.Size) == nil
	case "compact":
		return compact != nil && compact(ev.Slices, ev.Slice, ev.Tier) == nil
	case "reload":
		if ev.Format != nil {
			patched := ev.Format.Clone()
			for _, cb := range reload {
				cb(patched)
			}
			m.mu.Lock()
			m.format = ev.Format
			m.mu.Unlock()
			return true
		}
	}
	return false
}

func (m *rpcMeta) ackEvent(id uint64, ok bool) {
	for m.ctx.Err() == nil {
		ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
		var ack bool
		err := m.call(ctx, "EventResult", eventResult{id, ok}, &ack)
		cancel()
		if err == nil && ack {
			return
		}
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
