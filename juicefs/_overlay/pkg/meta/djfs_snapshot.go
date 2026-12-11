package meta

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/juicedata/juicefs/pkg/djfsmonitor"
	"github.com/juicedata/juicefs/pkg/version"
)

// The caller holds MountServer.mu while attaching or detaching a worker.
// A busy volume shares the same counters across every client and read channel.
func (s *MountServer) attachActivity(w *worker) {
	name := w.init.Name
	v := s.volumes[name]
	if v == nil {
		v = &operationSet{started: time.Now(), global: &s.operations}
		s.volumes[name] = v
	}
	v.refs++
	w.activity.ref = djfsmonitor.SessionRef(w.init.WorkerKey)
	w.activity.volume = v
	w.activity.touch(time.Now())
}

func (s *MountServer) detachActivity(w *worker) {
	v := w.activity.volume
	v.refs--
	if v.refs == 0 {
		delete(s.volumes, w.init.Name)
	}
}

func openInodes(o *openfiles) int {
	if o == nil {
		return 0
	}
	o.Lock()
	defer o.Unlock()
	count := 0
	for _, file := range o.files {
		if file.refs > 0 {
			count++
		}
	}
	return count
}

func (w *worker) snapshot() djfsmonitor.Session {
	a := &w.activity
	cfg := &w.init.Config
	atime := ""
	switch cfg.AtimeMode {
	case NoAtime, RelAtime, StrictAtime:
		atime = cfg.AtimeMode
	}
	failures, calls := a.failures.Load(), a.calls.Load()
	return djfsmonitor.Session{
		Ref: a.ref, Volume: w.init.Name,
		SID: a.sid.Load(), ReadOnly: w.init.Config.ReadOnly || w.init.ReadOnly,
		HeartbeatSeconds: cfg.Heartbeat.Seconds(), OpenCacheSeconds: cfg.OpenCache.Seconds(),
		Retries: cfg.Retries, NoBGJob: cfg.NoBGJob, AtimeMode: atime,
		LastActivity: time.Unix(0, a.last.Load()).UTC(), OpenFiles: openInodes(w.native.getBase().of),
		Failures: failures, Calls: calls, MeanMS: float64(a.elapsedNS.Load()) / float64(max(1, calls)) / float64(time.Millisecond),
		LocalReads: int(a.local.Load()), DirectReads: int(a.direct.Load()), ProxyReads: int(a.proxy.Load()),
	}
}

type poolObserver interface {
	observePools([]*worker, []djfsmonitor.Session) []djfsmonitor.Pool
}

func (s *MountServer) snapshot(out http.ResponseWriter) {
	// Copy references only. Do not wait on a transaction, session lifecycle
	// lock, database checkout or the client's request lease while observing.
	s.mu.Lock()
	workers := make([]*worker, 0, len(s.workers))
	for _, h := range s.workers {
		if h != nil && !h.w.closing.Load() {
			workers = append(workers, h.w)
		}
	}
	s.mu.Unlock()
	now := time.Now()
	data := djfsmonitor.Snapshot{
		StartedAt: s.operations.started.UTC(), Version: version.Version(),
		PoolLimit: s.limit, LeaseSeconds: int(mountWorkerIdle / time.Second),
		Pools: []djfsmonitor.Pool{}, Operations: s.operations.snapshot(now),
		VolumeOperations: make(map[string][]djfsmonitor.Operation),
		Sessions:         make([]djfsmonitor.Session, len(workers)),
	}
	if s.direct != nil {
		data.ReadPort = s.direct.port
	}
	for i, w := range workers {
		data.Sessions[i] = w.snapshot()
		if _, seen := data.VolumeOperations[w.init.Name]; !seen {
			data.VolumeOperations[w.init.Name] = w.activity.volume.snapshot(now)
		}
	}
	if p, ok := s.pool.(poolObserver); ok {
		data.Pools = p.observePools(workers, data.Sessions)
	}
	sort.Slice(data.Sessions, func(i, j int) bool {
		a, b := data.Sessions[i], data.Sessions[j]
		if a.Volume != b.Volume {
			return a.Volume < b.Volume
		}
		if a.SID != b.SID {
			return a.SID < b.SID
		}
		return a.Ref < b.Ref
	})
	out.Header().Set("Cache-Control", "no-store")
	out.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(out).Encode(data)
}
