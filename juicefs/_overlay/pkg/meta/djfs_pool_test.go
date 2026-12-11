//go:build !nopg

package meta

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestDJFSMountPoolIsolation(t *testing.T) {
	const dsn = "postgres://user:secret@localhost/db?sslmode=disable&search_path=tenant"
	pool := newMountPool(4)
	opts := sqlPoolOptions{maxOpen: 8, maxIdle: 2, idleSeconds: 60}
	acquire := func(addr, prefix string, opts sqlPoolOptions) *xorm.Engine {
		t.Helper()
		engine, lease, err := pool.acquire(addr, prefix, opts)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, lease.release()) })
		return engine
	}
	a := acquire(dsn, "jfs_", opts)
	b := acquire(dsn, "jfs_", opts)
	require.NotSame(t, a, b)
	require.NotSame(t, a.DB(), b.DB())
	require.Same(t, a.DB().DB, b.DB().DB)
	require.Equal(t, 4, a.DB().Stats().MaxOpenConnections)
	for _, change := range [][2]string{
		{"secret", "rotated"}, {"user:", "other:"}, {"/db?", "/other?"}, {"localhost", "example.invalid"},
		{"tenant", "tenant2"}, {"sslmode=disable", "sslmode=require"},
	} {
		other := acquire(strings.Replace(dsn, change[0], change[1], 1), "jfs_", opts)
		require.NotSame(t, a.DB().DB, other.DB().DB)
	}
	require.NotSame(t, a.DB().DB, acquire(dsn, "jfs_alt_", opts).DB().DB)
	for _, other := range []sqlPoolOptions{
		{3, 2, 60, 0}, {8, 1, 60, 0}, {8, 2, 30, 0}, {8, 2, 60, 90},
	} {
		engine := acquire(dsn, "jfs_", other)
		require.NotSame(t, a.DB().DB, engine.DB().DB)
		require.Equal(t, min(other.maxOpen, 4), engine.DB().Stats().MaxOpenConnections)
	}
	addr := strings.Replace(dsn, ":secret", "", 1)
	t.Setenv("PGPASSWORD", "first")
	first := acquire(addr, "jfs_", opts)
	t.Setenv("PGPASSWORD", "second")
	require.NotSame(t, first.DB().DB, acquire(addr, "jfs_", opts).DB().DB)
}

func TestDJFSMountPoolConcurrentRelease(t *testing.T) {
	pool := newMountPool(0)
	const addr = "postgres://user@localhost/database?sslmode=disable"
	first, lease, err := pool.acquire(addr, "jfs_", sqlPoolOptions{})
	require.NoError(t, err)
	raw := first.DB().DB
	require.Equal(t, 32, raw.Stats().MaxOpenConnections)
	var group sync.WaitGroup
	for range 128 {
		group.Go(func() {
			engine, other, err := pool.acquire(addr, "jfs_", sqlPoolOptions{})
			if err != nil {
				t.Error(err)
				return
			}
			if raw != engine.DB().DB {
				t.Error("duplicate pool for the same database")
			}
			group.Go(func() { _ = other.release() })
			_ = other.release()
		})
	}
	group.Wait()
	require.Len(t, pool.entries, 1)
	for _, entry := range pool.entries {
		require.Equal(t, 1, entry.refs)
	}
	require.NoError(t, lease.release())
	require.Empty(t, pool.entries)
	next, other, err := pool.acquire(addr, "jfs_", sqlPoolOptions{})
	require.NoError(t, err)
	require.NotSame(t, raw, next.DB().DB)
	require.NoError(t, lease.release())
	require.Len(t, pool.entries, 1)
	require.NoError(t, other.release())
	require.Empty(t, pool.entries)
}

func TestDJFSMountPoolStartupFailure(t *testing.T) {
	pool := newMountPool(2)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := pool.newMeta(ctx, "localhost/db", DefaultConf())
	require.ErrorIs(t, err, context.Canceled)
	addr := "user@localhost/db?sslmode=disable&host=" + url.QueryEscape(t.TempDir())
	_, err = pool.newMeta(t.Context(), addr, DefaultConf())
	require.Error(t, err)
	require.Empty(t, pool.entries)
}

// Run against a disposable local PostgreSQL database. All JuiceFS tables are
// created by the native driver in an isolated schema.
func poolTestVolume(t *testing.T, maxOpen string) (*dbMeta, string) {
	t.Helper()
	dsn := os.Getenv("DJFS_POOL_TEST_DSN")
	if dsn == "" {
		t.Skip("set DJFS_POOL_TEST_DSN to run the PostgreSQL integration test")
	}
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	schema := "djfs_" + strings.ToLower(rand.Text())
	_, err = db.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.Exec("DROP SCHEMA " + schema + " CASCADE")
		require.NoError(t, err)
	})
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	query := u.Query()
	query.Set("search_path", schema)
	query.Set("table_prefix", "pool")
	query.Set("max_open_conns", maxOpen)
	u.RawQuery = query.Encode()
	addr := strings.TrimPrefix(u.String(), "postgres://")
	direct, err := newSQLMeta("postgres", addr, DefaultConf())
	require.NoError(t, err)
	t.Cleanup(func() { _ = direct.Shutdown() })
	require.NoError(t, direct.Init(&Format{Name: "test", DirStats: true}, false))

	return direct.(*dbMeta), addr
}

func openPoolTestSession(ctx context.Context, pool *mountPool, addr string) (*dbMeta, error) {
	conf := DefaultConf()
	conf.CaseInsensi = true
	conf.existingSchemaOnly = true
	native, err := pool.newMeta(ctx, addr, conf)
	if err != nil {
		return nil, err
	}
	m := native.(*dbMeta)
	m.mountStop = func() {}
	if _, err = m.Load(false); err == nil {
		err = m.NewSession(true)
	}
	if err != nil {
		_ = m.Shutdown()
		return nil, err
	}
	return m, nil
}

func TestDJFSMountPoolPostgres(t *testing.T) {
	direct, addr := poolTestVolume(t, "1")
	pool := newMountPool(4)
	var a, b *dbMeta
	defer func() {
		if a != nil {
			_ = a.CloseSession()
			_ = a.Shutdown()
		}
		if b != nil {
			_ = b.CloseSession()
			_ = b.Shutdown()
		}
	}()
	a, err := openPoolTestSession(t.Context(), pool, addr)
	require.NoError(t, err)
	b, err = openPoolTestSession(t.Context(), pool, addr)
	require.NoError(t, err)
	raw := b.db.DB().DB
	require.NotSame(t, a.baseMeta, b.baseMeta)
	require.NotEqual(t, a.sid, b.sid)
	require.Same(t, a.db.DB().DB, raw)
	require.NotSame(t, direct.db.DB().DB, raw)
	require.Equal(t, 1, raw.Stats().MaxOpenConnections)
	_, err = a.GetSession(b.sid, true)
	require.NoError(t, err)
	var inode Ino
	var attr Attr
	require.Zero(t, a.Mkdir(Background(), RootInode, "Child", 0755, 0, 0, &inode, &attr))
	require.NoError(t, a.DumpMeta(io.Discard, RootInode, 4, false, false, true))
	require.NoError(t, a.CloseSession())
	require.NoError(t, a.Shutdown())
	require.NoError(t, a.Shutdown())
	a = nil
	runtime.GC()
	runtime.GC()
	require.NoError(t, raw.Ping())
	_, err = b.GetSession(b.sid, true)
	require.NoError(t, err)
	require.Len(t, pool.entries, 1)

	conn, err := raw.Conn(t.Context())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = pool.newMeta(ctx, addr, DefaultConf())
	require.NoError(t, conn.Close())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, b.CloseSession())
	require.NoError(t, b.Shutdown())
	b = nil
	require.Empty(t, pool.entries)
	require.Error(t, raw.Ping())
	require.NoError(t, direct.db.Ping())
}

func TestDJFSMountPoolPostgresScale(t *testing.T) {
	direct, addr := poolTestVolume(t, "0")
	const limit = 8
	pool := newMountPool(limit)
	mounts := make([]*dbMeta, 1000)
	var wg sync.WaitGroup
	opening := make(chan struct{}, 64)
	for i := range mounts {
		wg.Go(func() {
			opening <- struct{}{}
			defer func() { <-opening }()
			m, err := openPoolTestSession(t.Context(), pool, addr)
			if err != nil {
				t.Error(err)
				return
			}
			mounts[i] = m
		})
	}
	wg.Wait()

	count, err := direct.db.Count(&session2{})
	if err != nil || count != int64(len(mounts)) {
		t.Errorf("unexpected active session count %d: %v", count, err)
	}
	sids := make(map[uint64]bool, len(mounts))
	var shared *sql.DB
	for _, m := range mounts {
		if m == nil {
			continue
		}
		if shared == nil {
			shared = m.db.DB().DB
		}
		if shared != m.db.DB().DB || m.sid == 0 || sids[m.sid] {
			t.Errorf("unexpected database or duplicate SID %d", m.sid)
		}
		sids[m.sid] = true
		wg.Go(func() {
			session, err := m.GetSession(m.sid, true)
			if err != nil || session == nil || session.Sid != m.sid {
				t.Errorf("read SID %d: %v", m.sid, err)
			}
		})
	}
	wg.Wait()
	if shared != nil {
		stats := shared.Stats()
		if stats.MaxOpenConnections != limit || stats.OpenConnections > limit {
			t.Errorf("unexpected pool size: %+v", stats)
		}
	}

	for _, m := range mounts {
		if m != nil {
			wg.Go(func() {
				if err := m.CloseSession(); err != nil {
					t.Error(err)
				}
				if err := m.Shutdown(); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	require.Len(t, sids, len(mounts))
	require.Empty(t, pool.entries)
	require.Zero(t, shared.Stats().OpenConnections)
	count, err = direct.db.Count(&session2{})
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestDJFSMountPoolPostgresDirStat(t *testing.T) {
	direct, addr := poolTestVolume(t, "8")
	pool := newMountPool(8)
	mounts := make([]*dbMeta, 16)
	for i := range mounts {
		m, err := openPoolTestSession(t.Context(), pool, addr)
		require.NoError(t, err)
		defer m.Shutdown()
		defer m.CloseSession()
		mounts[i] = m
	}
	_, err := direct.db.Delete(&dirStats{Inode: RootInode})
	require.NoError(t, err)
	var wg sync.WaitGroup
	for i, m := range mounts {
		wg.Go(func() {
			name := fmt.Sprintf("dir-%d", i)
			var inode Ino
			var attr Attr
			if st := m.Mkdir(Background(), RootInode, name, 0755, 0, 0, &inode, &attr); st != 0 {
				t.Error(st)
				return
			}
			if st := m.Rmdir(Background(), RootInode, name); st != 0 {
				t.Error(st)
				return
			}
			m.FlushSession()
			if _, st := m.doSyncDirStat(Background(), RootInode); st != 0 {
				t.Error(st)
			}
		})
	}
	wg.Wait()
	_, st := mounts[0].doSyncDirStat(Background(), RootInode)
	require.Zero(t, st)
	row := dirStats{Inode: RootInode}
	found, err := direct.db.Get(&row)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, dirStats{Inode: RootInode}, row)
}

// A failed eligibility check must not wait behind an unrelated PostgreSQL
// row lock. Only one of the competing eligible transactions can claim cleanup.
func TestDJFSMountCleanupElection(t *testing.T) {
	direct, addr := poolTestVolume(t, "8")
	pool := newMountPool(8)
	m, err := openPoolTestSession(t.Context(), pool, addr)
	require.NoError(t, err)
	defer m.Shutdown()
	defer m.CloseSession()
	const name = "testCleanupTime"
	ok, err := direct.setIfSmall(name, 100, 10)
	require.NoError(t, err)
	require.True(t, ok)
	s := direct.db.NewSession()
	defer s.Close()
	require.NoError(t, s.Begin())
	defer s.Rollback()
	c := counter{Name: name}
	ok, err = s.ForUpdate().Get(&c)
	require.NoError(t, err)
	require.True(t, ok)
	type outcome struct {
		won bool
		err error
	}
	results := make(chan outcome, 32)
	check := func(value int64) { won, err := m.setIfSmall(name, value, 10); results <- outcome{won, err} }
	go check(109)
	select {
	case result := <-results:
		require.NoError(t, result.err)
		require.False(t, result.won)
	case <-time.After(3 * time.Second):
		t.Fatal("unnecessary wait for timestamp row lock")
	}
	require.NoError(t, s.Commit())
	for range 32 {
		go check(110)
	}
	winners := 0
	for range 32 {
		result := <-results
		require.NoError(t, result.err)
		if result.won {
			winners++
		}
	}
	require.Equal(t, 1, winners)
}

// Use independent native and pooled clients on a prefixed volume. Neither the
// pool nor the stream may hide a committed change from a direct client.
func TestDJFSMountNodeReadParity(t *testing.T) {
	direct, addr := poolTestVolume(t, "1")
	m, err := openPoolTestSession(t.Context(), newMountPool(1), addr)
	require.NoError(t, err)
	defer m.Shutdown()
	defer m.CloseSession()
	m.conf.CaseInsensi = false
	ctx := Background()
	defer ctx.Cancel()
	var dir, file Ino
	const name = "name-\xff"
	require.Zero(t, m.Mkdir(ctx, RootInode, "private", 0700, 0, 0, &dir, &Attr{}))
	require.Zero(t, m.Mknod(ctx, dir, name, TypeFile, 0640, 0, 0, "", &file, &Attr{}))
	check := func(parent Ino, name string, want syscall.Errno) {
		t.Helper()
		var ino, other Ino
		var attr, otherAttr Attr
		require.Equal(t, want, direct.Lookup(ctx, parent, name, &ino, &attr, true))
		require.Equal(t, want, m.Lookup(ctx, parent, name, &other, &otherAttr, true))
		require.Equal(t, ino, other)
		require.Equal(t, attr, otherAttr)
		if want == 0 {
			attr, otherAttr = Attr{}, Attr{}
			require.Zero(t, direct.GetAttr(ctx, ino, &attr))
			require.Zero(t, m.GetAttr(ctx, ino, &otherAttr))
			require.Equal(t, attr, otherAttr)
		}
	}
	check(RootInode, "private", 0)
	check(dir, name, 0)
	check(dir, "absent", syscall.ENOENT)
	other := NewContext(77, 12345, []uint32{12346})
	defer other.Cancel()
	for _, db := range []*dbMeta{direct, m} {
		require.Equal(t, syscall.EACCES, db.Lookup(other, dir, name, new(Ino), new(Attr), true))
		require.Equal(t, syscall.ENOENT, db.GetAttr(ctx, 1<<42, &Attr{}))
	}
	require.Zero(t, m.Link(ctx, file, dir, "second", &Attr{}))
	check(dir, name, 0)
	check(dir, "second", 0)
	// Exercise all optional columns, high-bit numeric values and nanoseconds.
	n := node{Inode: file, Flags: 2, Mode: 06754, Uid: 1<<30 + 10, Gid: 1<<30 + 20, Length: 1 << 42,
		Rdev: 222, AccessACLId: 101, DefaultACLId: 202, Tier: 5,
		Atime: 1710000000123456, Mtime: 1710000000234567, Ctime: 1710000000345678,
		Atimensec: 123, Mtimensec: 234, Ctimensec: 345}
	_, err = direct.db.ID(file).Update(&n)
	require.NoError(t, err)
	check(dir, name, 0)
	// A nested read must see this uncommitted change even with a pool of one.
	s := m.db.NewSession()
	defer s.Close()
	require.NoError(t, s.Begin())
	defer s.Rollback()
	_, err = s.ID(file).Cols("mode").Update(&node{Mode: 0600})
	require.NoError(t, err)
	timeout := WrapWithTimeout(ctx, 2*time.Second)
	defer timeout.Cancel()
	inTxn := m.withMountTxn(timeout, s)
	var attr Attr
	require.Zero(t, m.doGetAttr(inTxn, file, &attr))
	require.Equal(t, uint16(0600), attr.Mode)
	require.Zero(t, m.doLookup(inTxn, dir, name, new(Ino), &attr))
	require.Equal(t, uint16(0600), attr.Mode)
	require.NoError(t, s.Rollback())
	check(dir, name, 0)
}

func TestDJFSMountPostgresDirectoryPages(t *testing.T) {
	direct, addr := poolTestVolume(t, "1")
	m, err := openPoolTestSession(t.Context(), newMountPool(1), addr)
	require.NoError(t, err)
	defer m.Shutdown()
	defer m.CloseSession()
	ctx := Background()
	defer ctx.Cancel()
	var dir, ino Ino
	require.Zero(t, m.Mkdir(ctx, RootInode, "dir", 0755, 0, 0, &dir, &Attr{}))
	native, remote := direct.getDirFetcher(), m.getDirFetcher()
	check := func(cursor any, off, limit int, plus bool) any {
		t.Helper()
		wantCursor, want, err := native(ctx, dir, cursor, off, limit, plus)
		require.NoError(t, err)
		gotCursor, got, err := remote(ctx, dir, cursor, off, limit, plus)
		require.NoError(t, err)
		require.Equal(t, wantCursor, gotCursor)
		require.Equal(t, want, got)
		return gotCursor
	}
	for _, plus := range []bool{false, true} {
		check(nil, 0, 5, plus)
	}
	for _, name := range []string{"z", "A", "same-prefix", "same-prefix2", "a\xff", "ax", "one"} {
		require.Zero(t, m.Mknod(ctx, dir, name, TypeFile, 0640, 0, 0, "", &ino, &Attr{}))
	}
	require.Zero(t, m.Link(ctx, ino, dir, "hard", &Attr{}))
	for _, plus := range []bool{false, true} {
		cursor := check(nil, 0, 3, plus)
		cursor = check(cursor, 3, 3, plus)
		cursor = check(cursor, 6, 3, plus)
		check(cursor, 8, 3, plus)
		for _, off := range []int{1, 5, 7, 8, 99} {
			check(nil, off, 2, plus)
		}
	}
	cursor := check(nil, 0, 3, true)
	require.Zero(t, m.Unlink(ctx, dir, "A", true))
	require.Zero(t, m.Mknod(ctx, dir, "b", TypeFile, 0600, 0, 0, "", &ino, &Attr{}))
	check(cursor, 3, 8, true)
	check(nil, 0, 40, true)
	// Compare the native handle and the wire representation, including
	// partial consumption, an exact EOF and mutations of an open directory.
	client := parityClient(t, m, true)
	for _, plus := range []bool{false, true} {
		control, st := direct.NewDirHandler(ctx, dir, plus, nil)
		require.Zero(t, st)
		d, st := client.NewDirHandler(ctx, dir, plus, nil)
		require.Zero(t, st)
		require.NotEmpty(t, d.(*rpcDir).entries)
		require.True(t, d.(*rpcDir).end)
		compare := func(off int) []*Entry {
			t.Helper()
			want, st := control.List(ctx, off)
			require.Zero(t, st)
			got, st := d.List(ctx, off)
			require.Zero(t, st)
			require.Equal(t, want, got)
			return got
		}
		initial := compare(0)
		// A seek to EOF supersedes an earlier partial read. A deletion
		// must not move an entry which the handle has already consumed.
		control.Read(3)
		d.Read(3)
		compare(len(initial))
		control.Delete(string(initial[5].Name))
		d.Delete(string(initial[5].Name))
		require.Len(t, compare(0), len(initial))
		for _, h := range []DirHandler{control, d} {
			h.Read(3)
			h.Delete(string(initial[2].Name))
			h.Delete(string(initial[4].Name))
		}
		updated := compare(3)
		require.Len(t, updated, len(initial)-4)
		compare(len(initial) - 1)
		for _, h := range []DirHandler{control, d} {
			h.Insert(ino, "added", &Attr{Typ: TypeFile})
		}
		compare(len(initial) - 1)
		compare(0)
		d.Close()
		control.Close()
	}
	// Force short native batches without changing the process-wide limit.
	short := parityClient(t, &smallPageNative{dbMeta: m}, true)
	d, st := short.NewDirHandler(ctx, dir, true, nil)
	require.Zero(t, st)
	defer d.Close()
	require.False(t, d.(*rpcDir).end)
	control, st := direct.NewDirHandler(ctx, dir, true, nil)
	require.Zero(t, st)
	defer control.Close()
	all, st := control.List(ctx, 0)
	require.Zero(t, st)
	for _, off := range []int{0, 2, 5, 8, 10, 4, 0} {
		got, st := d.List(ctx, off)
		require.Zero(t, st)
		require.LessOrEqual(t, off+len(got), len(all))
		require.Equal(t, all[off:off+len(got)], got)
		if off < len(all) {
			require.NotEmpty(t, got)
		}
		d.Read(off + len(got))
	}
	// An unversioned client still receives its first page via List.
	var opened, listed, closed dirReply
	require.NoError(t, client.call(ctx, "Directory", dirRequest{Op: "open", Inode: dir, Plus: true}, &opened))
	require.Zero(t, opened.errno())
	require.Empty(t, opened.Entries)
	require.False(t, opened.End)
	require.NoError(t, client.call(ctx, "Directory", dirRequest{Op: "list", ID: opened.ID}, &listed))
	require.Zero(t, listed.errno())
	require.Equal(t, all, listed.Entries)
	require.False(t, listed.End)
	require.NoError(t, client.call(ctx, "Directory", dirRequest{Op: "close", ID: opened.ID}, &closed))
	require.Zero(t, closed.errno())
	var value []byte
	require.Equal(t, ENOATTR, m.GetXattr(ctx, ino, "user.x", &value))
	for _, data := range [][]byte{{}, {0, 255, 1}, make([]byte, 65536)} {
		require.Zero(t, m.SetXattr(ctx, ino, "user.x", data, 0))
		var want []byte
		require.Zero(t, direct.GetXattr(ctx, ino, "user.x", &want))
		require.Zero(t, m.GetXattr(ctx, ino, "user.x", &value))
		require.Equal(t, want, value)
	}
	// Test reads on the only connection while an update is uncommitted.
	current := []byte("committed")
	require.Zero(t, direct.SetXattr(ctx, ino, "user.x", current, 0))
	require.Zero(t, m.GetXattr(ctx, ino, "user.x", &value))
	require.Equal(t, current, value)
	s := m.db.NewSession()
	defer s.Close()
	require.NoError(t, s.Begin())
	defer s.Rollback()
	_, err = s.Where("inode = ? AND name = ?", ino, "user.x").Cols("value").Update(&xattr{Value: []byte("in transaction")})
	require.NoError(t, err)
	timeout := WrapWithTimeout(ctx, 2*time.Second)
	defer timeout.Cancel()
	require.Zero(t, m.GetXattr(m.withMountTxn(timeout, s), ino, "user.x", &value))
	require.Equal(t, []byte("in transaction"), value)
	require.NoError(t, s.Rollback())
	require.Zero(t, m.GetXattr(ctx, ino, "user.x", &value))
	require.Equal(t, current, value)
}

type smallPageNative struct{ *dbMeta }

func (n *smallPageNative) NewDirHandler(ctx Context, ino Ino, plus bool, initial []*Entry) (DirHandler, syscall.Errno) {
	d, st := n.dbMeta.NewDirHandler(ctx, ino, plus, initial)
	if st != 0 {
		return nil, st
	}
	h := d.(*dbDirHandler)
	h.batchNum = 3
	var err error
	h.batch, err = h.fetch(ctx, 0)
	return h, errno(err)
}
