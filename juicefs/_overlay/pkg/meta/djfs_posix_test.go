package meta

import (
	"context"
	"net/http/httptest"
	"reflect"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// A FUSE request gets its effective GID from the kernel request header and
// its supplementary groups from the PID cache.
type effectiveGroupContext struct{ Context }

func (effectiveGroupContext) Gid() uint32 { return 117 }

type identityMeta struct{ Meta }

func (identityMeta) GetAttr(ctx Context, inode Ino, attr *Attr) syscall.Errno {
	ctx = ctx.WithValue(CtxKey("nested"), true)
	if inode != 1<<61 || !ctx.CheckPermission() || ctx.Uid() != 21 || ctx.Pid() != 32 ||
		!reflect.DeepEqual(ctx.Gids(), []uint32{33, 34}) || clientOS(ctx) != runtime.GOOS ||
		ctx.Value(CtxKey("behavior")) != "Hadoop" {
		return syscall.EINVAL
	}
	attr.Gid = ctx.Gid()
	attr.Parent = inode - 1
	return 0
}

func TestDJFSEffectiveGroup(t *testing.T) {
	m := parityClient(t, identityMeta{}, true)
	b := NewContext(32, 21, []uint32{33, 34})
	defer b.Cancel()
	ctx := effectiveGroupContext{b.WithValue(CtxKey("behavior"), "Hadoop")}
	var attr Attr
	if st := m.GetAttr(ctx, 1<<61, &attr); st != 0 || attr.Gid != 117 || attr.Parent != (1<<61)-1 {
		t.Fatalf("getattr status=%v GID=%d parent=%d", st, attr.Gid, attr.Parent)
	}
}

type namespaceMeta struct {
	Meta
	base *baseMeta
}

func (n namespaceMeta) getBase() *baseMeta                    { return n.base }
func (namespaceMeta) NewSession(bool) error                   { return nil }
func (namespaceMeta) InitMetrics(prometheus.Registerer)       {}
func (namespaceMeta) InitSharedMetrics(prometheus.Registerer) {}
func (n namespaceMeta) Mknod(ctx Context, parent Ino, name string, typ uint8, mode, mask uint16, rdev uint32, path string, ino *Ino, attr *Attr) syscall.Errno {
	return n.base.Mknod(ctx, parent, name, typ, mode, mask, rdev, path, ino, attr)
}

func TestDJFSPrefixedTrashName(t *testing.T) {
	old := TrashName
	defer func() { TrashName = old }()
	conf := DefaultConf()
	conf.ReadOnly, conf.DJPrefixInternal = true, true
	w := &worker{native: namespaceMeta{base: &baseMeta{conf: conf}}, init: workerInit{Config: *conf}}
	w.operations, w.endOperations = context.WithCancel(t.Context())
	defer w.endOperations()
	site := httptest.NewServer(w)
	defer site.Close()
	m := &rpcMeta{client: site.Client(), endpoint: site.URL + "/", ctx: t.Context()}
	var sid uint64
	// Retrying a lost NewSession reply keeps the same native namespace.
	for range 2 {
		if err := m.call(t.Context(), "NewSession", true, &sid); err != nil {
			t.Fatal(err)
		}
	}
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	// The native Mknod checks the reserved name before its read-only guard.
	for name, want := range map[string]syscall.Errno{".trash": syscall.EROFS, ".jfs.trash": syscall.EPERM} {
		if st := m.Mknod(ctx, RootInode, name, TypeFile, 0644, 0, 0, "", nil, nil); st != want {
			t.Fatalf("Mknod(%q) returned %v, want %v", name, st, want)
		}
	}
}

type waitingLockMeta struct{ Meta }

func (waitingLockMeta) Flock(ctx Context, ino Ino, owner uint64, lock uint32, block bool) syscall.Errno {
	<-ctx.Done()
	return syscall.EINTR
}

func TestDJFSDeadlineErrno(t *testing.T) {
	m := parityClient(t, waitingLockMeta{}, true)
	ctx := WrapWithTimeout(Background(), 30*time.Millisecond)
	defer ctx.Cancel()
	if st := m.Flock(ctx, 57, 12, F_WRLCK, true); st != syscall.ETIMEDOUT {
		t.Fatalf("metadata request with expired deadline returned %v", st)
	}
}

type platformMeta struct{ Meta }

func (platformMeta) Open(_ Context, _ Ino, flags uint32, attr *Attr) syscall.Errno {
	if flags != syscall.O_RDWR|syscall.O_TRUNC|syscall.O_APPEND|syscall.O_EXCL || attr == nil || !attr.Full {
		return syscall.EINVAL
	}
	attr.KeepCache = true
	return 0
}
func (platformMeta) SetXattr(_ Context, _ Ino, name string, value []byte, flags uint32) syscall.Errno {
	if flags != XattrReplace {
		return syscall.EINVAL
	}
	return ENOATTR
}
func (platformMeta) Getlk(_ Context, _ Ino, owner uint64, typ *uint32, start, end *uint64, pid *uint32) syscall.Errno {
	if *typ != F_WRLCK || owner != 1<<63 || *start != 1<<40 || *end != ^uint64(0) {
		return syscall.EINVAL
	}
	*typ, *pid, *end = F_RDLCK, 999, *start+10
	return 0
}

func TestDJFSDarwinPOSIXFlags(t *testing.T) {
	m := parityClient(t, platformMeta{}, true)
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	// Values from the Darwin syscall and x/sys/unix headers. Encode a Darwin
	// client request and have the worker invoke its native platform's methods.
	darwinOpen := openFlagSet{1, 2, 0x800, 8, 0x400, 0x20}
	darwinLock := flagValues{2, 1, 3}
	darwinXattr := flagValues{0, 2, 4}
	open := requestOpen{ArgFlags: translateOpen(2|0x800|8|0x400, darwinOpen, wireOpen), ArgAttr: packPointer(&Attr{Full: true})}
	var opened responseOpen
	if err := m.call(ctx, "Open", open, &opened); err != nil || opened.errno() != 0 || !opened.ArgAttr.Value.KeepCache {
		t.Fatalf("Darwin open flags: %v, status %v", err, opened.errno())
	}
	xattr := requestSetXattr{ArgFlags: translateValue(4, darwinXattr, wireValues)}
	var x responseSetXattr
	if err := m.call(ctx, "SetXattr", xattr, &x); err != nil || x.errno() != ENOATTR {
		t.Fatalf("Darwin replace-only xattr: %v, status %v", err, x.errno())
	}
	typ, start, end, pid := uint32(3), uint64(1<<40), ^uint64(0), uint32(7)
	wireType := translateValue(typ, darwinLock, wireValues)
	getlk := requestGetlk{42, 1 << 63, packPointer(&wireType), packPointer(&start), packPointer(&end), packPointer(&pid)}
	var lock responseGetlk
	if err := m.call(ctx, "Getlk", getlk, &lock); err != nil || lock.errno() != 0 ||
		translateValue(lock.ArgLtype.Value, wireValues, darwinLock) != 1 || lock.ArgPid.Value != 999 || lock.ArgEnd.Value != start+10 {
		t.Fatalf("Darwin conflicting lock: %v, response %+v", err, lock)
	}
}

type chrootMeta struct{ Meta }

func (chrootMeta) Chroot(Context, string) syscall.Errno { return syscall.ENOENT }

func TestDJFSChrootAfterHandoff(t *testing.T) {
	m := parityClient(t, chrootMeta{}, false)
	m.resumed = true
	m.conf = &Config{Subdir: "sub"}
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	if st := m.Chroot(ctx, "sub"); st != 0 {
		t.Fatalf("mount initialization entered the preserved subdirectory twice: %v", st)
	}
	if st := m.Chroot(ctx, "sub"); st != syscall.ENOENT {
		t.Fatalf("subsequent Chroot did not resolve against the new root: %v", st)
	}
}
