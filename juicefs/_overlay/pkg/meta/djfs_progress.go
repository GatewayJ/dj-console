package meta

import (
	"io"
	"net/http"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

// FUSE control commands read these counters while a metadata operation runs.
// Send snapshots on the operation's own HTTP response so concurrent commands,
// cancellations and completions each have a separate stream.
type progressFrame struct {
	First, Second uint64
	Final         bool
}

type progressResult struct {
	RPCStatus
	Summary *Summary
	Tree    *TreeSummary
}

func streamProgress(ctx Context, out http.ResponseWriter, snapshot func() progressFrame, run func() progressResult) {
	out.Header().Set("Content-Type", "application/msgpack")
	encoder := msgpack.NewEncoder(out)
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		var previous progressFrame
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				frame := snapshot()
				if frame == previous {
					continue
				}
				previous = frame
				if encoder.Encode(frame) != nil {
					ctx.Cancel()
					return
				}
				if flusher, ok := out.(http.Flusher); ok {
					flusher.Flush()
				}
			}
		}
	}()
	var result progressResult
	func() {
		// Always stop the writer before net/http releases the response writer.
		defer func() { close(done); <-stopped }()
		result = run()
	}()
	if response, ok := out.(*observedReply); ok && result.rpcFailed() {
		response.failed = true
	}
	frame := snapshot()
	frame.Final = true
	if encoder.Encode(frame) == nil {
		_ = encoder.Encode(result)
	}
}

func (m *rpcMeta) progress(ctx Context, op string, arg any, update func(progressFrame), result *progressResult) syscall.Errno {
	err := m.readReply(ctx, op, arg, func(body io.Reader) error {
		decoder := msgpack.NewDecoder(body)
		for {
			var frame progressFrame
			if err := decoder.Decode(&frame); err != nil {
				return err
			}
			update(frame)
			if frame.Final {
				return decoder.Decode(result)
			}
		}
	})
	if err != nil {
		return callErrno(ctx, err)
	}
	return result.errno()
}

type compactArgs struct {
	Inode   Ino
	Workers int
}
type treeArgs struct {
	Root       TreeSummary
	Depth, Top uint8
	Strict     bool
}
type summaryArgs struct {
	Inode             Ino
	Summary           Summary
	Recursive, Strict bool
}
type removeArgs struct {
	Parent    Ino
	Name      string
	SkipTrash bool
	Threads   int
	Count     rpcPointer[uint64]
}
type cloneArgs struct {
	SourceParent, Source, DestParent Ino
	Name                             string
	Mode                             uint8
	Mask                             uint16
	Concurrency                      uint8
	Count, Total                     uint64
}

func (m *rpcMeta) Compact(ctx Context, inode Ino, workers int, pre, post func()) syscall.Errno {
	var last progressFrame
	return m.progress(ctx, "Compact", compactArgs{inode, workers}, func(f progressFrame) {
		if pre != nil {
			for i := last.First; i < f.First; i++ {
				pre()
			}
		}
		if post != nil {
			for i := last.Second; i < f.Second; i++ {
				post()
			}
		}
		last = f
	}, &progressResult{})
}

func (m *rpcMeta) GetTreeSummary(ctx Context, root *TreeSummary, depth, top uint8, strict bool, update func(uint64, uint64)) syscall.Errno {
	if root == nil {
		return syscall.EINVAL
	}
	var last progressFrame
	var result progressResult
	st := m.progress(ctx, "GetTreeSummary", treeArgs{*root, depth, top, strict}, func(f progressFrame) {
		if update != nil && (last.First != f.First || last.Second != f.Second) {
			update(f.First-last.First, f.Second-last.Second)
		}
		last = f
	}, &result)
	if result.Tree != nil {
		*root = *result.Tree
	}
	return st
}

func (m *rpcMeta) GetSummary(ctx Context, inode Ino, summary *Summary, recursive, strict bool) syscall.Errno {
	if summary == nil {
		return syscall.EINVAL
	}
	var result progressResult
	st := m.progress(ctx, "GetSummary", summaryArgs{inode, *summary, recursive, strict}, func(f progressFrame) {
		atomic.StoreUint64(&summary.Files, f.First)
		atomic.StoreUint64(&summary.Size, f.Second)
	}, &result)
	if result.Summary != nil {
		summary.Length = result.Summary.Length
		summary.Dirs = result.Summary.Dirs
	}
	return st
}

func (m *rpcMeta) Remove(ctx Context, parent Ino, name string, skipTrash bool, threads int, count *uint64) syscall.Errno {
	return m.progress(ctx, "Remove", removeArgs{parent, name, skipTrash, threads, packPointer(count)}, func(f progressFrame) {
		if count != nil {
			atomic.StoreUint64(count, f.First)
		}
	}, &progressResult{})
}

func (m *rpcMeta) Clone(ctx Context, sourceParent, source, destParent Ino, name string, mode uint8, mask uint16, concurrency uint8, count, total *uint64) syscall.Errno {
	if count == nil || total == nil {
		return syscall.EINVAL
	}
	arg := cloneArgs{sourceParent, source, destParent, name, mode, mask, concurrency, atomic.LoadUint64(count), atomic.LoadUint64(total)}
	return m.progress(ctx, "Clone", arg, func(f progressFrame) {
		atomic.StoreUint64(count, f.First)
		atomic.StoreUint64(total, f.Second)
	}, &progressResult{})
}

func dispatchProgress(native Meta, ctx Context, out http.ResponseWriter, r *http.Request, op string) bool {
	var first, second atomic.Uint64
	snapshot := func() progressFrame { return progressFrame{First: first.Load(), Second: second.Load()} }
	var run func() progressResult
	switch op {
	case "Compact":
		var a compactArgs
		if decode(r, &a) != nil || a.Workers < 1 || a.Workers > 65535 {
			http.Error(out, "invalid compaction parameters", 400)
			return true
		}
		run = func() (result progressResult) {
			result.set(native.Compact(ctx, a.Inode, a.Workers, func() { first.Add(1) }, func() { second.Add(1) }))
			return
		}
	case "GetTreeSummary":
		var a treeArgs
		if decode(r, &a) != nil {
			http.Error(out, "invalid tree summary parameters", 400)
			return true
		}
		run = func() (result progressResult) {
			result.set(native.GetTreeSummary(ctx, &a.Root, a.Depth, a.Top, a.Strict, func(count, size uint64) { first.Add(count); second.Add(size) }))
			result.Tree = &a.Root
			return
		}
	case "GetSummary":
		var a summaryArgs
		if decode(r, &a) != nil {
			http.Error(out, "invalid summary parameters", 400)
			return true
		}
		snapshot = func() progressFrame {
			return progressFrame{First: atomic.LoadUint64(&a.Summary.Files), Second: atomic.LoadUint64(&a.Summary.Size)}
		}
		run = func() (result progressResult) {
			result.set(native.GetSummary(ctx, a.Inode, &a.Summary, a.Recursive, a.Strict))
			result.Summary = &a.Summary
			return
		}
	case "Remove":
		var a removeArgs
		if decode(r, &a) != nil {
			http.Error(out, "invalid removal parameters", 400)
			return true
		}
		snapshot = func() progressFrame { return progressFrame{First: atomic.LoadUint64(&a.Count.Value)} }
		run = func() (result progressResult) {
			result.set(native.Remove(ctx, a.Parent, a.Name, a.SkipTrash, a.Threads, a.Count.pointer()))
			return
		}
	case "Clone":
		var a cloneArgs
		if decode(r, &a) != nil {
			http.Error(out, "invalid clone parameters", 400)
			return true
		}
		snapshot = func() progressFrame {
			return progressFrame{First: atomic.LoadUint64(&a.Count), Second: atomic.LoadUint64(&a.Total)}
		}
		run = func() (result progressResult) {
			result.set(native.Clone(ctx, a.SourceParent, a.Source, a.DestParent, a.Name, a.Mode, a.Mask, a.Concurrency, &a.Count, &a.Total))
			return
		}
	default:
		return false
	}
	streamProgress(ctx, out, snapshot, run)
	return true
}
