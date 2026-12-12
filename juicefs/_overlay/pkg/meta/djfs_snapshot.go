package meta

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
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
	observePools([]*worker, map[*worker]*djfsmonitor.Session) []djfsmonitor.Pool
}

func (s *MountServer) snapshot(out http.ResponseWriter, query url.Values) {
	view, volume := query.Get("view"), query.Get("volume")
	now := time.Now()
	data := djfsmonitor.Snapshot{
		StartedAt: s.operations.started.UTC(), Version: version.Version(),
		PoolLimit: s.limit, LeaseSeconds: int(mountWorkerIdle / time.Second),
	}
	if s.direct != nil {
		data.ReadPort = s.direct.port
	}
	// Copy references under the registry lock. Sampling runs outside it.
	s.mu.Lock()
	var workers []*worker
	volumeActivity := s.volumes[volume]
	if view != "operations" {
		workers = make([]*worker, 0, len(s.workers))
		for _, h := range s.workers {
			if h != nil && !h.w.closing.Load() && (volume == "" || h.w.init.Name == volume) {
				workers = append(workers, h.w)
			}
		}
	}
	s.mu.Unlock()
	if view == "operations" {
		if volumeActivity != nil {
			data.VolumeOperations = map[string][]djfsmonitor.Operation{volume: volumeActivity.snapshot(now)}
		}
	} else {
		s.snapshotWorkers(&data, workers, view, query, now)
	}
	out.Header().Set("Cache-Control", "no-store")
	out.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(out).Encode(data)
}

func (s *MountServer) snapshotWorkers(data *djfsmonitor.Snapshot, workers []*worker, view string, query url.Values, now time.Time) {
	if view != "sessions" {
		data.Operations = s.operations.snapshot(now)
	}
	if view == "summary" {
		data.Channels = make(map[string]djfsmonitor.Channel, len(workers))
		for _, w := range workers {
			a := &w.activity
			data.Channels[a.ref] = djfsmonitor.Channel{Volume: w.init.Name, Reads: djfsmonitor.ReadChannels(int(a.direct.Load()), int(a.local.Load()), int(a.proxy.Load()))}
		}
	} else if view == "sessions" {
		refs := make(map[string]bool, len(query["ref"]))
		for _, ref := range query["ref"] {
			refs[ref] = true
		}
		sids := make(map[uint64]bool, len(query["sid"]))
		for _, id := range query["sid"] {
			if sid, err := strconv.ParseUint(id, 10, 64); err == nil && sid > 0 {
				sids[sid] = true
			}
		}
		selected := workers[:0]
		for _, w := range workers {
			sid := w.activity.sid.Load()
			if query.Has("sid") && sid > 0 {
				data.LinkedRefs = append(data.LinkedRefs, w.activity.ref)
			}
			if refs[w.activity.ref] || sids[sid] {
				selected = append(selected, w)
			}
		}
		workers = selected
	} else {
		data.VolumeOperations = make(map[string][]djfsmonitor.Operation)
		for _, w := range workers {
			if _, seen := data.VolumeOperations[w.init.Name]; !seen {
				data.VolumeOperations[w.init.Name] = w.activity.volume.snapshot(now)
			}
		}
	}
	var sessions map[*worker]*djfsmonitor.Session
	if view != "summary" {
		data.Sessions = make([]djfsmonitor.Session, len(workers))
		sessions = make(map[*worker]*djfsmonitor.Session, len(workers))
		for i, w := range workers {
			data.Sessions[i] = w.snapshot()
			sessions[w] = &data.Sessions[i]
		}
	}
	data.Pools = []djfsmonitor.Pool{}
	if p, ok := s.pool.(poolObserver); ok {
		data.Pools = p.observePools(workers, sessions)
	}
	if view == "sessions" {
		data.Pools = nil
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
}
