package meta

import (
	"math/bits"
	"net/http"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/juicedata/juicefs/pkg/djfsmonitor"
)

// Track one histogram per operation per active volume. Sessions keep only
// counters. A second histogram per operation survives the last volume close.
type operationSet struct {
	started time.Time
	global  *operationSet
	refs    int      // protected by MountServer.mu
	seen    sync.Map // fixed RPC name -> *operationCounts
}

type operationCounts struct {
	global   *operationCounts
	failures atomic.Uint64
	latency  [256]atomic.Uint64
	seconds  [60]atomic.Uint64
}

// Unknown paths must never become labels. Callback polling, handoff and
// metrics collection are not filesystem operations.
var measuredOperations = func() map[string]string {
	// Keep constant method names, never a substring retaining a request URL.
	names := map[string]string{"Directory": "Directory", "ReadQuota": "ReadQuota", "Status": "Status"}
	api := reflect.TypeFor[Meta]()
	for i := 0; i < api.NumMethod(); i++ {
		name := api.Method(i).Name
		switch name {
		case "NewSession", "Shutdown", "FlushSession", "DumpMeta", "DumpMetaV2", "ScanChangelog":
		default:
			names[name] = name
		}
	}
	return names
}()

func (s *operationSet) operation(name string) *operationCounts {
	if v, ok := s.seen.Load(name); ok {
		return v.(*operationCounts)
	}
	c := &operationCounts{}
	if s.global != nil {
		c.global = s.global.operation(name)
	}
	actual, _ := s.seen.LoadOrStore(name, c)
	return actual.(*operationCounts)
}

// Eight buckets per power of two, with exact microseconds below 16 us.
// Percentiles use the bucket upper bound, at most 12.5% above rounded us.
func latencyBucket(elapsed time.Duration) int {
	n := uint64(max(elapsed.Nanoseconds()-1, 0) / 1000)
	shift := max(bits.Len64(n)-4, 0)
	return min(shift*8+int(n>>shift), 255)
}

func upperMillis(bucket int) float64 {
	shift := max(bucket/8-1, 0)
	return float64(uint64(bucket-shift*8+1)<<shift) / 1000
}

func (c *operationCounts) add(second uint64, bucket int, failed bool) {
	// Publish the call before its failure. The snapshot reads these in
	// reverse order so concurrent failures never exceed the call count.
	c.latency[bucket].Add(1)
	if failed {
		c.failures.Add(1)
	}
	// A single CAS publishes a new timestamp and count together. A delayed
	// writer may not reset a slot that has already rolled into a later minute.
	slot := &c.seconds[second%uint64(len(c.seconds))]
	for {
		prev := slot.Load()
		ts := prev >> 32
		if ts > second {
			return
		}
		next := second<<32 | 1
		if ts == second {
			next = prev + 1
		}
		if slot.CompareAndSwap(prev, next) {
			return
		}
	}
}

func (s *operationSet) snapshot(now time.Time) []djfsmonitor.Operation {
	result := make([]djfsmonitor.Operation, 0)
	span := max(1.0, min(now.Sub(s.started).Seconds(), 60.0))
	s.seen.Range(func(key, v any) bool {
		c := v.(*operationCounts)
		op := djfsmonitor.Operation{Name: key.(string), Failures: c.failures.Load()}
		var bins [256]uint64
		for i := range bins {
			bins[i] = c.latency[i].Load()
			op.Calls += bins[i]
		}
		if op.Calls == 0 {
			return true
		}
		for i := range c.seconds {
			slot := c.seconds[i].Load()
			if age := now.Unix() - int64(slot>>32); age >= 0 && age < 60 {
				op.QPS += float64(uint32(slot))
			}
		}
		op.QPS /= span
		var sum uint64
		for i, n := range bins {
			sum += n
			if op.P50MS == 0 && sum*100 >= op.Calls*50 {
				op.P50MS = upperMillis(i)
			}
			if op.P95MS == 0 && sum*100 >= op.Calls*95 {
				op.P95MS = upperMillis(i)
			}
			if sum*100 >= op.Calls*99 {
				op.P99MS = upperMillis(i)
				break
			}
		}
		result = append(result, op)
		return true
	})
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

type workerActivity struct {
	ref                             string
	volume                          *operationSet
	sid, calls, failures, elapsedNS atomic.Uint64
	last, local, direct, proxy      atomic.Int64
}

func (a *workerActivity) touch(at time.Time) {
	n := at.UnixNano()
	for prev := a.last.Load(); prev < n; prev = a.last.Load() {
		if a.last.CompareAndSwap(prev, n) {
			break
		}
	}
}

func (a *workerActivity) observe(name string, start time.Time, failed bool) {
	now := time.Now()
	a.touch(now)
	a.calls.Add(1)
	if failed {
		a.failures.Add(1)
	}
	elapsed := now.Sub(start)
	a.elapsedNS.Add(uint64(elapsed))
	bucket := latencyBucket(elapsed)
	for c := a.volume.operation(name); c != nil; c = c.global {
		c.add(uint64(now.Unix()), bucket, failed)
	}
}

func (s RPCStatus) rpcFailed() bool { return s.Code != "" || s.Failed }

func failedReply(v any) bool {
	switch r := v.(type) {
	case interface{ rpcFailed() bool }:
		return r.rpcFailed()
	case listedLocks:
		return r.Failed
	case sessionReply:
		return r.Failed
	case sessionsReply:
		return r.Failed
	case statusReply:
		return r.Failed
	case quotaReply:
		return r.Failed
	}
	return false
}

// Only ordinary RPCs use this wrapper. Upgrades keep their original writer
// and the read stream stores its status in the reusable frame buffer.
type observedReply struct {
	http.ResponseWriter
	failed bool
}

func (w *observedReply) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *observedReply) WriteHeader(status int) {
	if status >= 400 {
		w.failed = true
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *observedReply) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if err != nil {
		w.failed = true
	}
	return n, err
}
func (w *observedReply) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }
