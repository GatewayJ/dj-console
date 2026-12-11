package meta

import (
	"context"
	"net/http"
	"sync"
	"syscall"
)

type dirRequest struct {
	Op         string
	ID         uint64
	Inode      Ino
	Plus       bool
	Entries    []*Entry
	Offset     int
	ReadOffset *int
	Name       string
	Attr       *Attr
}
type dirReply struct {
	RPCStatus
	ID      uint64
	Entries []*Entry
}

// The native directory handler expects the VFS handle lock to protect Read and
// the backing slice returned by List. Hold the corresponding worker lock until
// the encoder has finished using that slice.
type workerDir struct {
	sync.Mutex
	handle DirHandler
}

func (w *worker) directory(ctx Context, out http.ResponseWriter, r *http.Request) {
	var a dirRequest
	var reply dirReply
	if decode(r, &a) != nil || a.Offset < 0 || (a.ReadOffset != nil && *a.ReadOffset < 0) {
		http.Error(out, "invalid directory request", 400)
		return
	}
	if a.Op == "open" {
		d, st := w.native.NewDirHandler(ctx, a.Inode, a.Plus, a.Entries)
		reply.set(st)
		if st == 0 {
			reply.ID = w.serial.Add(1)
			w.dirs.Store(reply.ID, &workerDir{handle: d})
		}
	} else if value, ok := w.dirs.Load(a.ID); ok {
		d := value.(*workerDir)
		d.Lock()
		defer d.Unlock()
		if d.handle == nil {
			reply.set(syscall.EBADF)
		} else {
			if a.ReadOffset != nil {
				d.handle.Read(*a.ReadOffset)
			}
			switch a.Op {
			case "list":
				entries, st := d.handle.List(ctx, a.Offset)
				reply.Entries = entries
				reply.set(st)
			case "insert":
				d.handle.Insert(a.Inode, a.Name, a.Attr)
			case "delete":
				d.handle.Delete(a.Name)
			case "read":
				d.handle.Read(a.Offset)
			case "close":
				w.dirs.Delete(a.ID)
				d.handle.Close()
				d.handle = nil
			default:
				reply.set(syscall.EINVAL)
			}
		}
	} else {
		reply.set(syscall.EBADF)
	}
	writeValue(out, reply)
}

type rpcDir struct {
	m             *rpcMeta
	id            uint64
	mu            sync.Mutex
	start         int
	entries       []*Entry
	pendingOffset *int
	failed        syscall.Errno
}

func (m *rpcMeta) NewDirHandler(ctx Context, inode Ino, plus bool, initial []*Entry) (DirHandler, syscall.Errno) {
	var reply dirReply
	if err := m.call(ctx, "Directory", dirRequest{Op: "open", Inode: inode, Plus: plus, Entries: initial}, &reply); err != nil {
		return nil, callErrno(ctx, err)
	}
	if st := reply.errno(); st != 0 {
		return nil, st
	}
	return &rpcDir{m: m, id: reply.ID}, 0
}

// The caller holds mu. A failed invalidation has an unknown result on the
// worker. Report that error on the next read instead of returning stale entries.
func (d *rpcDir) op(ctx context.Context, a dirRequest) dirReply {
	a.ID = d.id
	a.ReadOffset = d.pendingOffset
	var reply dirReply
	if err := d.m.call(ctx, "Directory", a, &reply); err != nil {
		reply.set(callErrno(ctx, err))
	} else {
		d.pendingOffset = nil
	}
	return reply
}
func (d *rpcDir) List(ctx Context, offset int) ([]*Entry, syscall.Errno) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failed != 0 {
		return nil, d.failed
	}
	if offset < 0 {
		return nil, syscall.EINVAL
	}
	// A native batch typically spans many FUSE reads. Send it across the
	// network once, including when the kernel requests smaller read buffers.
	if offset >= d.start && offset-d.start < len(d.entries) {
		return d.entries[offset-d.start:], 0
	}
	r := d.op(ctx, dirRequest{Op: "list", Offset: offset})
	if st := r.errno(); st != 0 {
		return nil, st
	}
	d.start, d.entries = offset, r.Entries
	return d.entries, 0
}
func (d *rpcDir) change(arg dirRequest) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.entries = nil
	if d.failed == 0 {
		d.failed = d.op(d.m.ctx, arg).errno()
	}
}
func (d *rpcDir) Insert(ino Ino, name string, attr *Attr) {
	d.change(dirRequest{Op: "insert", Inode: ino, Name: name, Attr: attr})
}
func (d *rpcDir) Delete(name string) { d.change(dirRequest{Op: "delete", Name: name}) }
func (d *rpcDir) Read(offset int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pendingOffset = &offset
}
func (d *rpcDir) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.id == 0 {
		return
	}
	d.op(d.m.ctx, dirRequest{Op: "close"})
	d.id = 0
	d.entries = nil
	d.failed = syscall.EBADF
}

// FUSE stores file handles across a supervisor handoff, but its saved state
// contains no native directory cursors. The replacement process opens its own.
func (w *worker) closeDirectories() {
	w.dirs.Range(func(id, value any) bool {
		d := value.(*workerDir)
		d.Lock()
		w.dirs.Delete(id)
		if d.handle != nil {
			d.handle.Close()
			d.handle = nil
		}
		d.Unlock()
		return true
	})
}
