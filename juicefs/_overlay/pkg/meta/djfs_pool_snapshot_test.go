//go:build !nopg

package meta

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDJFSMountSnapshotSharedPool(t *testing.T) {
	direct, addr := poolTestVolume(t, "1")
	f := Format{Name: "test", UUID: "monitor", Storage: "s3", Bucket: "private", DirStats: true}
	require.NoError(t, direct.Init(&f, true))
	s := NewMountServer(t.Context(), 16)
	defer s.Close()
	for _, key := range []string{"worker-a", "worker-b"} {
		conf := workerInit{WorkerKey: key, MetaURL: "postgres://" + addr, Name: f.Name, UUID: f.UUID, Storage: f.Storage, Bucket: f.Bucket, Config: *DefaultConf()}
		body, err := json.Marshal(conf)
		require.NoError(t, err)
		out := serverRequest(s, "POST", "/workers", "", body)
		require.Equal(t, 201, out.Code, out.Body.String())
		require.Equal(t, 200, serverRequest(s, "POST", "/NewSession", key, []byte{0x80, 0xc3}).Code)
	}
	s.mu.Lock()
	n := s.workers["worker-a"].w.native.(*dbMeta)
	s.mu.Unlock()
	n.txRestart.WithLabelValues("test").Add(2)
	n.of.Open(42, &Attr{})
	n.of.Open(42, &Attr{})
	n.of.Open(43, &Attr{})
	n.of.Close(43)
	// An observer must still work while the only connection is checked out.
	conn, err := n.db.DB().DB.Conn(t.Context())
	require.NoError(t, err)
	defer conn.Close()
	snap := readServerSnapshot(t, s)
	require.Len(t, snap.Pools, 1)
	p := snap.Pools[0]
	require.NotZero(t, p.ID)
	require.Equal(t, 1, p.Limit)
	require.Equal(t, 2, p.References)
	require.Equal(t, []string{"test"}, p.Volumes)
	require.Equal(t, 1, p.InUse)
	require.GreaterOrEqual(t, p.TxRetries, uint64(2))
	require.Len(t, snap.Sessions, 2)
	require.Equal(t, p.TxRetries, snap.Sessions[0].TxRetries+snap.Sessions[1].TxRetries)
	require.GreaterOrEqual(t, snap.Sessions[0].TxRetries, uint64(2))
	require.Equal(t, NoAtime, snap.Sessions[0].AtimeMode)
	require.Equal(t, DefaultConf().Retries, snap.Sessions[0].Retries)
	require.Equal(t, DefaultConf().Heartbeat.Seconds(), snap.Sessions[0].HeartbeatSeconds)
	require.NotZero(t, snap.Sessions[0].SID)
	require.NotEqual(t, snap.Sessions[0].SID, snap.Sessions[1].SID)
	require.Equal(t, p.ID, snap.Sessions[0].PoolID)
	require.Equal(t, p.ID, snap.Sessions[1].PoolID)
	require.Equal(t, 1, snap.Sessions[0].OpenFiles+snap.Sessions[1].OpenFiles)
	require.NoError(t, conn.Close())
	require.Equal(t, 204, serverRequest(s, "DELETE", "/worker-state", "worker-a", nil).Code)
	require.Eventually(t, func() bool {
		st := readServerSnapshot(t, s)
		return len(st.Pools) == 1 && st.Pools[0].References == 1 && len(st.Sessions) == 1
	}, time.Second*5, time.Millisecond*10)
	s.Close()
	require.Empty(t, readServerSnapshot(t, s).Pools)
}
