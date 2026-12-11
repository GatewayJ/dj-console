package meta

import (
	"io"
	"syscall"
	"time"

	"github.com/juicedata/juicefs/pkg/utils"
)

// Mount credentials expose the filesystem operations used by VFS. Administrative
// commands use the Console's existing administrative connection.
func (*rpcMeta) Init(*Format, bool) error                         { return syscall.ENOTSUP }
func (*rpcMeta) Reset() error                                     { return syscall.ENOTSUP }
func (*rpcMeta) LoadMeta(io.Reader) error                         { return syscall.ENOTSUP }
func (*rpcMeta) LoadMetaV2(Context, io.Reader, *LoadOption) error { return syscall.ENOTSUP }
func (*rpcMeta) ScanDeletedObject(Context, trashSliceScan, pendingSliceScan, trashFileScan, pendingFileScan) error {
	return syscall.ENOTSUP
}
func (*rpcMeta) CleanStaleSessions(Context) {}
func (*rpcMeta) CleanupTrashBefore(Context, time.Time, func(int), *CleanupTrashStats) syscall.Errno {
	return syscall.ENOTSUP
}
func (*rpcMeta) CleanupDetachedNodesBefore(Context, time.Time, func()) {}
func (*rpcMeta) CompactAll(Context, int, *utils.Bar) syscall.Errno     { return syscall.ENOTSUP }
func (*rpcMeta) ListSlices(Context, map[Ino][]Slice, bool, bool, func()) syscall.Errno {
	return syscall.ENOTSUP
}
func (*rpcMeta) Check(Context, string, *CheckOpt) error                { return syscall.ENOTSUP }
func (*rpcMeta) ScanUserGroupUsage(Context) error                      { return syscall.ENOTSUP }
func (*rpcMeta) StoreToken(Context, []byte) (uint32, syscall.Errno)    { return 0, syscall.ENOTSUP }
func (*rpcMeta) UpdateToken(Context, uint32, []byte) syscall.Errno     { return syscall.ENOTSUP }
func (*rpcMeta) LoadToken(Context, uint32) ([]byte, syscall.Errno)     { return nil, syscall.ENOTSUP }
func (*rpcMeta) DeleteTokens(Context, []uint32) syscall.Errno          { return syscall.ENOTSUP }
func (*rpcMeta) ListTokens(Context) (map[uint32][]byte, syscall.Errno) { return nil, syscall.ENOTSUP }
func (*rpcMeta) GetDirStat(Context, Ino) (*dirStat, syscall.Errno)     { return nil, syscall.ENOTSUP }
func (*rpcMeta) chroot(Ino)                                            {}

// An RPC client has no local storage engine. Status delegates to the native
// worker, where the base metadata and its cached format actually live.
func (*rpcMeta) getBase() *baseMeta { return nil }
