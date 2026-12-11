package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Measure dispatch and serialization without transport or database latency.
func BenchmarkDJFSReadDispatch(b *testing.B) {
	for _, op := range []string{"GetAttr", "Lookup"} {
		b.Run(op, func(b *testing.B) {
			base, cancel := context.WithCancel(b.Context())
			defer cancel()
			native := &streamReadNative{}
			w := &worker{ctx: base, native: native, started: true}
			w.operations, w.endOperations = context.WithCancel(base)
			defer w.endOperations()
			h := mountWorkerHandler{w: w, lease: newWorkerLease(time.Minute)}
			who := caller{PID: 41, UID: 42, GIDs: []uint32{53}}
			var arg any = requestGetAttr{1 << 61, packPointer(new(Attr))}
			if op == "Lookup" {
				gid := uint32(117)
				who = caller{PID: 32, UID: 21, PrimaryGroup: &gid, GIDs: []uint32{33, 34}, Check: true, Behavior: "Hadoop", OS: "darwin"}
				arg = requestLookup{RootInode, "file", packPointer(new(Ino)), packPointer(new(Attr)), true}
			}
			var buf rpcBody
			if err := (mountPayload{who: &who, arg: arg}).encode(&buf, true); err != nil {
				b.Fatal(err)
			}
			frame := readFrame{op: op, data: buf.Bytes()}
			reply := &readStreamCodec{readResponse: readResponse{header: make(http.Header), compact: true}}
			b.ReportAllocs()
			for b.Loop() {
				if !h.handleReadFrame(base, frame, reply) {
					b.Fatal("dispatch failed")
				}
			}
			if int(native.calls.Load()) != b.N {
				b.Fatal("missing call")
			}
		})
	}
}

// A peer can send multiple frames before reading the first response. Alternate
// identities and include a large frame between small frames to exercise both
// input buffers and the decoder's scratch release.
func TestDJFSReadStreamPipelinedIdentities(t *testing.T) {
	native := &streamReadNative{}
	site, _ := readServerFixture(t, native)
	conn := openReadPeer(t, site, "POST", "stream-key", readProtocol, nil, 101)
	var batch bytes.Buffer
	const count = 32
	for i := range count {
		who := caller{PID: 41, UID: 42, GIDs: []uint32{53}}
		if i%2 == 1 {
			who.UID = 999
		}
		if i == 11 {
			who.Behavior = strings.Repeat("z", 8192)
		}
		data := streamRequestData(t, who, requestGetAttr{1 << 61, packPointer(new(Attr))})
		batch.WriteByte(readOpcode("GetAttr"))
		batch.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
		batch.Write(data)
	}
	if _, err := batch.WriteTo(conn); err != nil {
		t.Fatal(err)
	}
	for i := range count {
		var result responseGetAttr
		readStreamReply(t, conn, &result)
		want := syscall.Errno(0)
		if i%2 == 1 {
			want = syscall.EACCES
		}
		if result.errno() != want {
			t.Fatalf("response %d returned %v, want %v", i, result.errno(), want)
		}
	}
	if native.calls.Load() != count {
		t.Fatal("incorrect dispatch count")
	}
}

func TestDJFSReadLeaseCancellationRace(t *testing.T) {
	lease := newWorkerLease(time.Minute)
	for range 150 {
		ctx, cancel := context.WithCancel(t.Context())
		release, ok := lease.track(ctx)
		if !ok {
			t.Fatal("healthy lease expired")
		}
		go cancel()
		release()
		release()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		lease.mu.Lock()
		n := lease.requests
		lease.mu.Unlock()
		if n == 0 {
			return
		}
		if n < 0 || time.Now().After(deadline) {
			t.Fatalf("after racing cancellation and release: %d active requests", n)
		}
		time.Sleep(time.Millisecond)
	}
}
