package meta

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Run tests through the HTTP and MessagePack paths used by a paired mount.
func parityClient(t *testing.T, native Meta, active bool) *rpcMeta {
	t.Helper()
	w := &worker{native: native, ctx: t.Context(), init: workerInit{ClientBucket: "https://external/bucket"}}
	w.started = active
	w.operations, w.endOperations = context.WithCancel(t.Context())
	t.Cleanup(w.endOperations)
	site := httptest.NewServer(w)
	t.Cleanup(site.Close)
	return &rpcMeta{endpoint: site.URL + "/", client: site.Client(), ctx: t.Context()}
}

type progressNative struct {
	Meta
	observed chan struct{}
}

func (n *progressNative) GetTreeSummary(ctx Context, tree *TreeSummary, depth, top uint8, strict bool, update func(uint64, uint64)) syscall.Errno {
	update(4, 256)
	select {
	case <-n.observed:
	case <-ctx.Done():
		return syscall.EINTR
	}
	update(2, 32)
	tree.Files = 6
	return 0
}
func (n *progressNative) Compact(ctx Context, inode Ino, workers int, pre, post func()) syscall.Errno {
	for i := 0; i < 7; i++ {
		pre()
	}
	for i := 0; i < 3; i++ {
		post()
	}
	return syscall.ENOSPC
}
func TestDJFSControlProgress(t *testing.T) {
	n := &progressNative{observed: make(chan struct{})}
	m := parityClient(t, n, true)
	c, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx := WrapContext(c)
	defer ctx.Cancel()
	tree := TreeSummary{Inode: RootInode}
	var count, size uint64
	st := m.GetTreeSummary(ctx, &tree, 3, 10, true, func(files, bytes uint64) {
		count += files
		size += bytes
		if count == 4 {
			close(n.observed)
		}
	})
	if st != 0 || count != 6 || size != 288 || tree.Files != 6 {
		t.Fatalf("tree status=%v files=%d size=%d result=%d", st, count, size, tree.Files)
	}
	var scanned, compacted int
	st = m.Compact(ctx, RootInode, 2, func() { scanned++ }, func() { compacted++ })
	if st != syscall.ENOSPC || scanned != 7 || compacted != 3 {
		t.Fatalf("compact status=%v progress=%d/%d", st, compacted, scanned)
	}
}

// The request remains cancellable after the response headers and a progress
// frame have arrived. This is the blocking case for FUSE control commands.
type cancelProgressNative struct {
	Meta
	finished chan struct{}
}

func (n *cancelProgressNative) GetTreeSummary(ctx Context, root *TreeSummary, depth, top uint8, strict bool, update func(uint64, uint64)) syscall.Errno {
	defer close(n.finished)
	update(1, 8)
	<-ctx.Done()
	return syscall.EINTR
}
func TestDJFSControlProgressCancellation(t *testing.T) {
	n := &cancelProgressNative{finished: make(chan struct{})}
	m := parityClient(t, n, true)
	parent, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ctx := WrapContext(parent)
	defer ctx.Cancel()
	var observed bool
	st := m.GetTreeSummary(ctx, &TreeSummary{Inode: RootInode}, 1, 2, true, func(uint64, uint64) { observed = true; ctx.Cancel() })
	if st != syscall.EINTR || !observed {
		t.Fatalf("interrupt after progress=%v: %v", observed, st)
	}
	select {
	case <-n.finished:
	case <-parent.Done():
		t.Fatal("worker did not interrupt native operation")
	}
}

type directoryNative struct {
	Meta
	handle *countedDir
}

func (n *directoryNative) NewDirHandler(Context, Ino, bool, []*Entry) (DirHandler, syscall.Errno) {
	return n.handle, 0
}

type countedDir struct {
	DirHandler
	lists, offset, lastDeletion atomic.Int32
}

func (d *countedDir) List(Context, int) ([]*Entry, syscall.Errno) {
	d.lists.Add(1)
	return []*Entry{{Inode: 2}, {Inode: 3}, {Inode: 4}}, 0
}
func (d *countedDir) Read(offset int) { d.offset.Store(int32(offset)) }
func (d *countedDir) Delete(string)   { d.lastDeletion.Store(d.offset.Load()) }
func (d *countedDir) Close()          {}

func TestDJFSDirectoryReadsUseOneNativeBatch(t *testing.T) {
	h := &countedDir{}
	m := parityClient(t, &directoryNative{handle: h}, true)
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	dir, st := m.NewDirHandler(ctx, 1, true, nil)
	if st != 0 {
		t.Fatal(st)
	}
	defer dir.Close()
	for i := 0; i < 3; i++ {
		entries, st := dir.List(ctx, i)
		if st != 0 || len(entries) != 3-i || entries[0].Inode != Ino(i+2) {
			t.Fatalf("offset %d got %v %v", i, entries, st)
		}
		dir.Read(i + 1)
	}
	if h.lists.Load() != 1 {
		t.Fatalf("sent the same directory batch %d times", h.lists.Load())
	}
	dir.Delete("obsolete")
	if h.lastDeletion.Load() != 3 {
		t.Fatal("directory mutation used stale FUSE offset")
	}
	_, st = dir.List(ctx, 1)
	if st != 0 || h.lists.Load() != 2 {
		t.Fatal("directory invalidation did not refresh the native list")
	}
}

type inspectNative struct{ Meta }

func (*inspectNative) getBase() *baseMeta {
	b := &baseMeta{}
	b.setFormat(&Format{Name: "example", Bucket: "https://private/bucket", AccessKey: "stored-id", SecretKey: "stored-secret", SessionToken: "stored-token", EncryptKey: "data-key"})
	return b
}
func (*inspectNative) ListSessions() ([]*Session, error) { return []*Session{{Sid: 15}}, nil }
func (*inspectNative) GetSession(id uint64, detail bool) (*Session, error) {
	return &Session{Sid: id}, nil
}
func (*inspectNative) StatFS(_ Context, _ Ino, total, avail, used, free *uint64) syscall.Errno {
	*total = 100
	*avail = 40
	*used = 6
	*free = 14
	return 0
}
func (*inspectNative) HandleQuota(_ Context, cmd uint8, key string, typ uint32, qs map[string]*Quota, strict, repair, create bool) error {
	qs[key] = &Quota{MaxInodes: 7}
	return nil
}

func TestDJFSInspectWithoutCreatingMountSession(t *testing.T) {
	m := parityClient(t, &inspectNative{}, false)
	var s Sections
	if err := Status(t.Context(), m, false, &s); err != nil {
		t.Fatal(err)
	}
	f := s.Setting
	if f.Bucket != "https://external/bucket" || f.AccessKey != "" || f.SecretKey != "" || f.SessionToken != "" || f.EncryptKey != "" {
		t.Fatal("status exposed stored credentials or the server storage endpoint")
	}
	if s.Stat.UsedSpace != 60 || len(s.Sessions) != 1 || s.Sessions[0].Sid != 15 {
		t.Fatal("status omitted native statistics or sessions")
	}
	if s, err := m.GetSession(17, true); err != nil || s.Sid != 17 {
		t.Fatal("session details unavailable")
	}
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	qs := make(map[string]*Quota)
	if err := m.HandleQuota(ctx, QuotaGet, "/", DirQuotaType, qs, false, false, false); err != nil || qs["/"].MaxInodes != 7 {
		t.Fatal("stored quota unavailable")
	}
	if err := m.HandleQuota(ctx, QuotaSet, "/", DirQuotaType, qs, false, false, false); err != syscall.ENOTSUP {
		t.Fatal("quota mutation accepted by inspection route")
	}
}
