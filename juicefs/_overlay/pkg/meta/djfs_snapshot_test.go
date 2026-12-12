package meta

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/juicedata/juicefs/pkg/djfsmonitor"
	"github.com/stretchr/testify/require"
)

func readServerSnapshot(t *testing.T, s *MountServer) djfsmonitor.Snapshot {
	t.Helper()
	out := serverRequest(s, "GET", "/snapshot", "", nil)
	require.Equal(t, http.StatusOK, out.Code)
	require.Equal(t, "no-store", out.Header().Get("Cache-Control"))
	var snap djfsmonitor.Snapshot
	require.NoError(t, json.Unmarshal(out.Body.Bytes(), &snap))
	return snap
}

func TestDJFSMountSnapshotPrivate(t *testing.T) {
	s := NewMountServer(t.Context(), 12)
	defer s.Close()
	s.pool = &serverTestPool{}
	out := httptest.NewRecorder()
	s.ServeHTTP(out, httptest.NewRequest("GET", "/snapshot", nil))
	require.Equal(t, http.StatusForbidden, out.Code)
	require.Equal(t, http.StatusForbidden, serverRequest(s, "GET", "/snapshot", "key", nil).Code)
	require.Equal(t, http.StatusMethodNotAllowed, serverRequest(s, "POST", "/snapshot", "", nil).Code)
	snap := readServerSnapshot(t, s)
	require.True(t, s.Idle())
	require.Empty(t, snap.Sessions)
	require.Equal(t, 12, snap.PoolLimit)
	require.NotEmpty(t, snap.Version)
	require.False(t, snap.StartedAt.IsZero())
	const key = "snapshot-secret-worker-key"
	body, err := json.Marshal(workerInit{
		WorkerKey: key, Name: "volume", UUID: "uuid", Storage: "s3", Bucket: "private", Shards: 2,
		MetaURL: "postgres://db/volume", ReadOnly: true, Info: SessionInfo{MountPoint: "private-mount-path"},
		Config: Config{Heartbeat: time.Millisecond, OpenCache: 1500 * time.Millisecond, NoBGJob: true, AtimeMode: "private-atime", Subdir: "private-directory"},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, serverRequest(s, "POST", "/workers", "", body).Code)
	require.Equal(t, http.StatusOK, serverRequest(s, "POST", "/NewSession", key, []byte{0x80, 0xc3}).Code)
	require.Equal(t, http.StatusBadRequest, serverRequest(s, "POST", "/Lookup", key, nil).Code)
	require.Equal(t, http.StatusBadRequest, serverRequest(s, "POST", "/private-request-name", key, nil).Code)
	s.mu.Lock()
	h := s.workers[key]
	h.w.activity.sid.Store(7) // The in-memory test backend does not assign a native SID.
	s.mu.Unlock()
	h.lease.mu.Lock()
	deadline := h.lease.deadline
	h.lease.mu.Unlock()
	snap = readServerSnapshot(t, s)
	require.Len(t, snap.Sessions, 1)
	require.Equal(t, djfsmonitor.SessionRef(key), snap.Sessions[0].Ref)
	require.True(t, snap.Sessions[0].ReadOnly)
	require.True(t, snap.Sessions[0].NoBGJob)
	require.Equal(t, 1.0, snap.Sessions[0].HeartbeatSeconds)
	require.Equal(t, 1.5, snap.Sessions[0].OpenCacheSeconds)
	require.Empty(t, snap.Sessions[0].AtimeMode)
	require.Equal(t, uint64(1), snap.Sessions[0].Failures)
	require.Len(t, snap.Operations, 1)
	require.Equal(t, "Lookup", snap.Operations[0].Name)
	require.Equal(t, uint64(1), snap.Operations[0].Failures)
	require.Len(t, snap.VolumeOperations["volume"], 1)
	readView := func(query string) djfsmonitor.Snapshot {
		t.Helper()
		out := serverRequest(s, "GET", "/snapshot?"+query, "", nil)
		require.Equal(t, http.StatusOK, out.Code)
		var view djfsmonitor.Snapshot
		require.NoError(t, json.Unmarshal(out.Body.Bytes(), &view))
		return view
	}
	summary := readView("view=summary")
	require.Equal(t, snap.Operations[0].Calls, summary.Operations[0].Calls)
	require.Empty(t, summary.Sessions)
	require.Empty(t, summary.VolumeOperations)
	require.Equal(t, "volume", summary.Channels[snap.Sessions[0].Ref].Volume)
	page := readView("view=sessions&ref=" + snap.Sessions[0].Ref)
	require.Equal(t, snap.Sessions, page.Sessions)
	require.Empty(t, page.VolumeOperations)
	require.Empty(t, readView("view=sessions&ref=missing").Sessions)
	selected := readView("view=sessions&volume=volume&sid=" + strconv.FormatUint(snap.Sessions[0].SID, 10))
	require.Equal(t, snap.Sessions, selected.Sessions)
	require.Equal(t, []string{snap.Sessions[0].Ref}, selected.LinkedRefs)
	operations := readView("view=operations&volume=volume")
	require.Equal(t, snap.VolumeOperations["volume"][0].Calls, operations.VolumeOperations["volume"][0].Calls)
	require.Empty(t, operations.Sessions)
	raw := serverRequest(s, "GET", "/snapshot", "", nil).Body.String()
	for _, secret := range []string{key, "db/volume", "private", "credential", "data-key", "worker-secret"} {
		require.NotContains(t, raw, secret)
	}
	h.lease.mu.Lock()
	unchanged := h.lease.deadline == deadline && h.lease.requests == 0
	h.lease.mu.Unlock()
	require.True(t, unchanged)
	s.Close()
	snap = readServerSnapshot(t, s)
	require.Empty(t, snap.VolumeOperations)
	require.Empty(t, snap.Sessions)
	require.Len(t, snap.Operations, 1)
}

func TestDJFSMountOperationDistribution(t *testing.T) {
	now := time.Unix(1700000000, 0)
	s := &operationSet{started: now.Add(-time.Hour)}
	c := s.operation("Lookup")
	for i := range 100 {
		us := 1
		if i >= 50 {
			us = 100
		}
		if i >= 95 {
			us = 1000
		}
		c.add(uint64(now.Unix()), latencyBucket(time.Duration(us)*time.Microsecond), i >= 95)
	}
	c.add(uint64(now.Unix())-60, latencyBucket(time.Second), true)
	stats := s.snapshot(now)[0]
	require.Equal(t, uint64(101), stats.Calls)
	require.Equal(t, uint64(6), stats.Failures)
	require.InDelta(t, 100.0/60, stats.QPS, 0.0001)
	require.InDelta(t, 0.1, stats.P50MS, 0.0125)
	require.InDelta(t, 1.0, stats.P95MS, 0.125)
	require.InDelta(t, 1.0, stats.P99MS, 0.125)
	require.Zero(t, s.snapshot(now.Add(time.Minute))[0].QPS)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 1000 {
				s.operation("Lookup").add(uint64(now.Unix())+60, 5, false)
			}
		})
	}
	wg.Wait()
	require.Equal(t, uint64(16101), s.snapshot(now)[0].Calls)
	require.InDelta(t, 16000.0/60, s.snapshot(now.Add(time.Minute))[0].QPS, 0.0001)
}

func TestDJFSMountObserveHTTPAndStream(t *testing.T) {
	site, h := readServerFixture(t, &streamReadNative{})
	h.w.activity.volume = &operationSet{started: time.Now()}
	c := openReadPeer(t, site, "POST", "stream-key", readProtocol, nil, 101)
	arg := requestGetAttr{1 << 61, packPointer(new(Attr))}
	for _, who := range []caller{{PID: 41, UID: 42, GIDs: []uint32{53}}, {}} {
		body := streamRequestData(t, who, arg)
		require.Equal(t, 200, serverRequest(h, "POST", "/GetAttr", "stream-key", body).Code)
		writeStreamRequest(t, c, 1, uint32(len(body)), body)
		var reply responseGetAttr
		readStreamReply(t, c, &reply)
		require.Equal(t, who.UID == 0, reply.errno() != 0)
	}
	require.Equal(t, int64(1), h.w.activity.proxy.Load())
	ops := h.w.activity.volume.snapshot(time.Now())
	require.Len(t, ops, 1)
	require.Equal(t, uint64(4), ops[0].Calls)
	require.Equal(t, uint64(2), ops[0].Failures)
	require.NotZero(t, h.w.activity.last.Load())
	require.NoError(t, c.Close())
	require.Eventually(t, func() bool { return h.w.activity.proxy.Load() == 0 }, time.Second, time.Millisecond)
}

func BenchmarkDJFSObserveRPC(b *testing.B) {
	now := time.Now()
	all := &operationSet{started: now}
	volume := &operationSet{started: now, global: all}
	volume.operation("GetAttr")
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		a := workerActivity{volume: volume}
		for pb.Next() {
			a.observe("GetAttr", time.Now(), false)
		}
	})
}

func BenchmarkDJFSObserveSnapshot1000(b *testing.B) {
	s := NewMountServer(b.Context(), 16)
	defer s.Close()
	v := &operationSet{started: time.Now(), global: &s.operations}
	for i := range 1000 {
		w := &worker{init: workerInit{Name: "volume"}, native: namespaceMeta{base: &baseMeta{of: &openfiles{files: map[Ino]*openFile{1: {refs: 1}}}}}}
		w.activity.volume = v
		w.activity.sid.Store(uint64(i + 1))
		w.activity.observe("Lookup", time.Now(), false)
		w.activity.ref = djfsmonitor.SessionRef(string(rune(i)))
		s.workers[w.activity.ref] = &mountWorkerHandler{w: w}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		s.snapshot(httptest.NewRecorder(), nil)
	}
}

// Exercise concurrent collection, local opens and volume churn without
// retaining per-session histograms or incrementing counters from observation.
func TestDJFSMountObserveChurn(t *testing.T) {
	s := NewMountServer(t.Context(), 16)
	defer s.Close()
	const rounds = 250
	var wg sync.WaitGroup
	for index := range 4 {
		wg.Go(func() {
			key := string(rune('a' + index))
			for i := range rounds {
				files := &openfiles{files: make(map[Ino]*openFile)}
				w := &worker{init: workerInit{Name: key + string(rune('a'+i)), WorkerKey: key}, native: namespaceMeta{base: &baseMeta{of: files}}}
				s.mu.Lock()
				s.attachActivity(w)
				s.workers[key] = &mountWorkerHandler{w: w}
				s.mu.Unlock()
				for n := range 8 {
					files.Open(1, nil)
					w.activity.observe("GetAttr", time.Now(), n%2 == 0)
					files.Close(1)
				}
				s.mu.Lock()
				s.detachActivity(w)
				delete(s.workers, key)
				s.mu.Unlock()
			}
		})
	}
	for range 64 {
		snap := readServerSnapshot(t, s)
		for _, v := range snap.Sessions {
			require.LessOrEqual(t, v.Failures, v.Calls)
		}
		for _, op := range snap.Operations {
			require.LessOrEqual(t, op.Failures, op.Calls)
		}
	}
	wg.Wait()
	snap := readServerSnapshot(t, s)
	require.Empty(t, s.volumes)
	require.Empty(t, snap.Sessions)
	require.Len(t, snap.Operations, 1)
	require.Equal(t, uint64(4*rounds*8), snap.Operations[0].Calls)
	require.Equal(t, uint64(4*rounds*4), snap.Operations[0].Failures)
}
