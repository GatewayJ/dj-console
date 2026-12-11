package meta

import (
	"context"
	"net/http"
	"syscall"
)

// These wire values are stable across Linux, macOS and Windows. Only the open
// flags examined by v1.4.2's native metadata layer are part of this protocol.
type openFlagSet [6]uint32

var nativeOpen = openFlagSet{syscall.O_WRONLY, syscall.O_RDWR, syscall.O_EXCL, syscall.O_APPEND, syscall.O_TRUNC, 0x20}
var wireOpen = openFlagSet{1, 2, 4, 8, 16, 32}

func translateOpen(flags uint32, from, to openFlagSet) uint32 {
	var result uint32
	for i, bit := range from {
		if flags&bit != 0 {
			result |= to[i]
		}
	}
	return result
}

type flagValues [3]uint32

var nativeLock = flagValues{F_UNLCK, F_RDLCK, F_WRLCK}
var nativeXattr = flagValues{XattrCreateOrReplace, XattrCreate, XattrReplace}
var wireValues = flagValues{0, 1, 2}

func translateValue(value uint32, from, to flagValues) uint32 {
	for i, v := range from {
		if value == v {
			return to[i]
		}
	}
	return ^uint32(0)
}

type listedPLock struct {
	Owner  ownerKey
	Record plockRecord
}
type listedFLock struct {
	Owner ownerKey
	Type  string
}
type listedLocks struct {
	P      []listedPLock
	F      []listedFLock
	Failed bool
}

func (w *worker) listLocks(ctx Context, out http.ResponseWriter, r *http.Request) {
	serveTyped(out, r, func(inode Ino) listedLocks {
		posix, flocks, err := w.native.ListLocks(ctx, inode)
		result := listedLocks{Failed: err != nil}
		for _, p := range posix {
			record := p.plockRecord
			record.Type = translateValue(record.Type, nativeLock, wireValues)
			result.P = append(result.P, listedPLock{p.ownerKey, record})
		}
		for _, f := range flocks {
			result.F = append(result.F, listedFLock{f.ownerKey, f.Type})
		}
		return result
	})
}
func (m *rpcMeta) ListLocks(ctx context.Context, inode Ino) ([]PLockItem, []FLockItem, error) {
	var r listedLocks
	if err := m.call(ctx, "ListLocks", inode, &r); err != nil {
		return nil, nil, err
	}
	if r.Failed {
		return nil, nil, syscall.EIO
	}
	posix := make([]PLockItem, 0, len(r.P))
	for _, p := range r.P {
		p.Record.Type = translateValue(p.Record.Type, wireValues, nativeLock)
		posix = append(posix, PLockItem{p.Owner, p.Record})
	}
	flocks := make([]FLockItem, 0, len(r.F))
	for _, f := range r.F {
		flocks = append(flocks, FLockItem{f.Owner, f.Type})
	}
	return posix, flocks, nil
}
