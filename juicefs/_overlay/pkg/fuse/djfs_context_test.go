//go:build linux || darwin

package fuse

import (
	"context"
	"testing"

	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/juicedata/juicefs/pkg/meta"
	"github.com/juicedata/juicefs/pkg/vfs"
)

type rpcFuseMeta struct{ meta.Meta }

func (rpcFuseMeta) Name() string { return "djfs" }

func TestDJFSFuseExplicitCancellation(t *testing.T) {
	fs := &fileSystem{conf: &vfs.Config{}, v: &vfs.VFS{Meta: rpcFuseMeta{}}}
	kernel := make(chan struct{})
	header := &fuse.InHeader{}
	ctx := fs.newContext(kernel, header)
	defer releaseContext(ctx)
	copy := ctx.WithValue(meta.CtxKey("behavior"), "Hadoop").(*fuseContext)
	parent, interrupt := copy.RPCInterrupt()
	if parent.Err() != nil || interrupt != kernel {
		t.Fatal("new FUSE request has incorrect cancellation state")
	}
	ctx.Cancel() // vfs.handle.cancelOp interrupts a blocking Setlk or Flock.
	if !copy.Canceled() || parent.Err() != context.Canceled {
		t.Fatal("explicit FUSE cancellation did not reach the active RPC")
	}
	select {
	case <-kernel:
		t.Fatal("VFS cancellation closed the kernel interrupt channel")
	default:
	}
}
