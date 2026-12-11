package meta

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

type streamReadNative struct {
	Meta
	calls atomic.Int32
}

func (m *streamReadNative) Lookup(ctx Context, parent Ino, name string, ino *Ino, attr *Attr, check bool) syscall.Errno {
	m.calls.Add(1)
	if !check || !ctx.CheckPermission() || ctx.Pid() != 32 || ctx.Uid() != 21 || ctx.Gid() != 117 ||
		!reflect.DeepEqual(ctx.Gids(), []uint32{33, 34}) || ctx.Value(CtxKey("behavior")) != "Hadoop" || clientOS(ctx) != "darwin" {
		return syscall.EACCES
	}
	if parent != RootInode || name != "file" {
		return syscall.ENOENT
	}
	*ino = 1 << 61
	*attr = Attr{Full: true, Parent: parent, Gid: ctx.Gid()}
	return 0
}

func (m *streamReadNative) GetAttr(ctx Context, ino Ino, attr *Attr) syscall.Errno {
	m.calls.Add(1)
	if ino != 1<<61 || ctx.CheckPermission() || ctx.Gid() != 53 || ctx.Uid() != 42 || ctx.Pid() != 41 {
		return syscall.EACCES
	}
	*attr = Attr{Full: true, Parent: ino - 1, Gid: ctx.Gid(), Length: ^uint64(0)}
	return 0
}

func readServerFixture(t *testing.T, native Meta) (*httptest.Server, mountWorkerHandler) {
	t.Helper()
	w := &worker{native: native, init: workerInit{WorkerKey: "stream-key"}, started: true}
	w.ctx, w.stop = context.WithCancel(t.Context())
	w.operations, w.endOperations = context.WithCancel(w.ctx)
	h := mountWorkerHandler{w: w, lease: newWorkerLease(time.Minute)}
	// httptest.Server.Close does not wait for hijacked connections.
	var handlers sync.WaitGroup
	site := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		h.ServeHTTP(out, r)
	}))
	t.Cleanup(func() {
		w.stop()
		site.Close()
		handlers.Wait()
	})
	return site, h
}

// Use an independent HTTP/1.1 peer and the wire format directly so the test
// cannot silently succeed through the client's fallback to ordinary HTTP.
func openReadPeer(t *testing.T, site *httptest.Server, method, key, protocol string, body []byte, want int) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", site.Listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, site.URL+"/read-stream", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol)
	req.Header.Set("X-Djfs-Worker-Key", key)
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		defer res.Body.Close()
	}
	if res.StatusCode != want {
		t.Fatalf("upgrade returned HTTP %d, want %d", res.StatusCode, want)
	}
	if want == 101 && (!strings.EqualFold(res.Header.Get("Connection"), "Upgrade") || res.Header.Get("Upgrade") != readProtocol) {
		t.Fatalf("invalid upgrade headers: %v", res.Header)
	}
	return conn
}

func streamRequestData(t *testing.T, who caller, arg any) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := msgpack.NewEncoder(&data).EncodeMulti(who, arg); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func writeStreamRequest(t *testing.T, c net.Conn, code byte, n uint32, data []byte) {
	t.Helper()
	header := [5]byte{code}
	binary.BigEndian.PutUint32(header[1:], n)
	if _, err := c.Write(append(header[:], data...)); err != nil {
		t.Fatal(err)
	}
}

func readStreamReply(t *testing.T, c net.Conn, dst any) {
	t.Helper()
	var size uint32
	if err := binary.Read(c, binary.BigEndian, &size); err != nil || size == 0 || size > maxReadFrame {
		t.Fatalf("invalid reply length %d: %v", size, err)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(c, body); err != nil {
		t.Fatal(err)
	}
	if err := msgpack.Unmarshal(body, dst); err != nil {
		t.Fatal(err)
	}
}

func expectReadPeerClosed(t *testing.T, c net.Conn) {
	t.Helper()
	var data [1]byte
	if n, err := c.Read(data[:]); n != 0 || err == nil {
		t.Fatalf("unexpected reply after stream close: %d bytes, %v", n, err)
	} else if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal("server kept the stream open")
	}
}

func TestDJFSReadStreamServerIdentity(t *testing.T) {
	native := &streamReadNative{}
	site, h := readServerFixture(t, native)
	c := openReadPeer(t, site, "POST", "stream-key", readProtocol, nil, 101)
	h.lease.mu.Lock()
	initial := h.lease.deadline
	h.lease.mu.Unlock()
	gid := uint32(117)
	who := caller{PID: 32, UID: 21, PrimaryGroup: &gid, GIDs: []uint32{33, 34}, Check: true, Behavior: "Hadoop", OS: "darwin"}
	q := requestLookup{RootInode, "absent", packPointer(new(Ino)), packPointer(new(Attr)), true}
	for _, want := range []syscall.Errno{syscall.ENOENT, 0} {
		data := streamRequestData(t, who, q)
		writeStreamRequest(t, c, 2, uint32(len(data)), data)
		var result responseLookup
		readStreamReply(t, c, &result)
		if result.errno() != want {
			t.Fatalf("lookup returned %v, want %v", result.errno(), want)
		}
		if want == 0 && (!result.ArgInode.Present || !result.ArgAttr.Present || result.ArgInode.Value != 1<<61 ||
			!result.ArgAttr.Value.Full || result.ArgAttr.Value.Gid != gid) {
			t.Fatal("lookup lost native attributes")
		}
		q.ArgName = "file"
	}
	// A different process on the same mount supplies its own caller identity.
	who = caller{PID: 41, UID: 42, GIDs: []uint32{53}}
	arg := requestGetAttr{1 << 61, packPointer(new(Attr))}
	data := streamRequestData(t, who, arg)
	writeStreamRequest(t, c, 1, uint32(len(data)), data)
	var result responseGetAttr
	readStreamReply(t, c, &result)
	if result.errno() != 0 || !result.ArgAttr.Present || result.ArgAttr.Value.Parent != (1<<61)-1 ||
		result.ArgAttr.Value.Length != ^uint64(0) || result.ArgAttr.Value.Gid != 53 {
		t.Fatal("getattr lost the per-frame identity or 64-bit attributes")
	}
	h.lease.mu.Lock()
	renewed := h.lease.deadline.After(initial) && h.lease.requests == 0
	h.lease.mu.Unlock()
	if !renewed || native.calls.Load() != 3 {
		t.Fatal("stream must renew per completed operation without holding a permanent lease")
	}
	h.w.stop()
	expectReadPeerClosed(t, c)
}

func TestDJFSReadStreamServerLimits(t *testing.T) {
	native := &streamReadNative{}
	site, _ := readServerFixture(t, native)
	openReadPeer(t, site, "POST", "bad-key", readProtocol, nil, 401)
	openReadPeer(t, site, "GET", "stream-key", readProtocol, nil, 400)
	openReadPeer(t, site, "POST", "stream-key", "wrong", nil, 400)
	openReadPeer(t, site, "POST", "stream-key", readProtocol, []byte{1}, 400)
	for _, tc := range []struct {
		code byte
		size uint32
		body []byte
	}{
		{1, 0, nil}, {1, maxReadFrame + 1, nil}, {2, ^uint32(0), nil},
		{3, 1, []byte{0}}, {1, 1, []byte{0xc1}}, {2, 1, []byte{0x80}},
	} {
		c := openReadPeer(t, site, "POST", "stream-key", readProtocol, nil, 101)
		writeStreamRequest(t, c, tc.code, tc.size, tc.body)
		expectReadPeerClosed(t, c)
	}
	if native.calls.Load() != 0 {
		t.Fatal("invalid frame reached native metadata")
	}
	c := openReadPeer(t, site, "POST", "stream-key", readProtocol, nil, 101)
	who := caller{PID: 41, UID: 42, GIDs: []uint32{53}, Behavior: strings.Repeat("x", maxReadFrame-512)}
	arg := requestGetAttr{1 << 61, packPointer(new(Attr))}
	who.Behavior += strings.Repeat("x", maxReadFrame-len(streamRequestData(t, who, arg)))
	data := streamRequestData(t, who, arg)
	if len(data) != maxReadFrame {
		t.Fatalf("test payload has %d bytes", len(data))
	}
	writeStreamRequest(t, c, 1, maxReadFrame, data)
	var result responseGetAttr
	readStreamReply(t, c, &result)
	if result.errno() != 0 || native.calls.Load() != 1 {
		t.Fatal("valid frame at the size limit was rejected")
	}
}

func TestDJFSReadStreamServerShutdown(t *testing.T) {
	n := &drainingMeta{reading: make(chan struct{}), finished: make(chan struct{})}
	site, h := readServerFixture(t, n)
	c := openReadPeer(t, site, "POST", "stream-key", readProtocol, nil, 101)
	data := streamRequestData(t, caller{}, requestGetAttr{42, packPointer(new(Attr))})
	writeStreamRequest(t, c, 1, uint32(len(data)), data)
	select {
	case <-n.reading:
	case <-time.After(3 * time.Second):
		t.Fatal("stream never entered native getattr")
	}
	revoke := time.AfterFunc(3*time.Second, h.w.stop)
	res := serverRequest(h, "POST", "/Shutdown", "stream-key", []byte{0x80, 0xc3})
	if !revoke.Stop() {
		t.Fatal("shutdown did not cancel the in-flight read")
	}
	if res.Code != 200 || !n.cleaned.Load() || h.w.ctx.Err() == nil {
		t.Fatal("shutdown did not drain the in-flight stream operation before closing its session")
	}
	// The interrupted call can finish writing its errno before cancellation.
	if _, err := io.Copy(io.Discard, c); err != nil {
		t.Fatal(err)
	}
}

type blockedStreamRead struct {
	Meta
	started chan Context
	release chan struct{}
}

func (n *blockedStreamRead) GetAttr(ctx Context, _ Ino, _ *Attr) syscall.Errno {
	n.started <- ctx
	// A database driver may take longer to return than the canceled request.
	<-n.release
	return syscall.EINTR
}

func TestDJFSReadStreamServerDisconnect(t *testing.T) {
	n := &blockedStreamRead{started: make(chan Context, 1), release: make(chan struct{})}
	defer close(n.release)
	site, h := readServerFixture(t, n)
	c := openReadPeer(t, site, "POST", "stream-key", readProtocol, nil, 101)
	data := streamRequestData(t, caller{}, requestGetAttr{42, packPointer(new(Attr))})
	writeStreamRequest(t, c, 1, uint32(len(data)), data)
	var op Context
	select {
	case op = <-n.started:
	case <-time.After(3 * time.Second):
		t.Fatal("stream never entered native getattr")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-op.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("client disconnect did not cancel the active metadata request")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		h.lease.mu.Lock()
		active := h.lease.requests
		h.lease.mu.Unlock()
		if active == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("disconnected stream retained %d active lease requests", active)
		}
		time.Sleep(time.Millisecond)
	}
	if h.w.ctx.Err() != nil {
		t.Fatal("disconnect retired the whole native session")
	}
}

type streamXattrNative struct{ Meta }

func (*streamXattrNative) GetXattr(_ Context, ino Ino, name string, value *[]byte) syscall.Errno {
	if ino != 1<<61 || name != "user.large" {
		return ENOATTR
	}
	*value = bytes.Repeat([]byte{0, 255}, 32768)
	return 0
}

func TestDJFSReadStreamExtended(t *testing.T) {
	for code, op := range readOperations {
		if code > 0 && (!replayableMountCall(op) || readOpcode(op) != byte(code)) {
			t.Fatalf("invalid read operation %d %q", code, op)
		}
	}
	_, handler := readServerFixture(t, &streamXattrNative{Meta: &inspectNative{}})
	var upgrades atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/original/read-stream" || r.Header.Get(readFormatHeader) != readFormat {
			t.Errorf("unexpected HTTP fallback: %s", r.URL.Path)
			http.Error(w, "unexpected call", 400)
			return
		}
		upgrades.Add(1)
		r.URL.Path = "/read-stream"
		r.Header.Set("X-Djfs-Worker-Key", "stream-key")
		handler.ServeHTTP(w, r)
	}))
	defer site.Close()
	m := recoveringClient(t, site.URL)
	m.reads = newMountReadStream(1)
	defer m.reads.close()
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	var v []byte
	if st := m.GetXattr(ctx, 1<<61, "user.large", &v); st != 0 || !bytes.Equal(v, bytes.Repeat([]byte{0, 255}, 32768)) {
		t.Fatalf("full xattr: status %v length %d", st, len(v))
	}
	v = nil
	if st := m.GetXattr(ctx, 1<<61, "user.missing", &v); st != ENOATTR {
		t.Fatalf("missing xattr: %v", st)
	}
	var total, avail, used, free uint64
	if st := m.StatFS(ctx, 1, &total, &avail, &used, &free); st != 0 || total != 100 || avail != 40 || used != 6 || free != 14 {
		t.Fatalf("StatFS: %v %d %d %d %d", st, total, avail, used, free)
	}
	if upgrades.Load() != 1 {
		t.Fatalf("expected one stream, got %d", upgrades.Load())
	}
}
