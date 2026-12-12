package meta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type serverTestPool struct {
	closes, releases atomic.Int32
}

type serverTestMeta struct {
	namespaceMeta
	pool *serverTestPool
}

func (m *serverTestMeta) Load(check bool) (*Format, error) { return m.base.Load(check) }
func (m *serverTestMeta) OnMsg(id uint32, cb MsgCallback)  { m.base.OnMsg(id, cb) }
func (m *serverTestMeta) OnReload(cb func(*Format))        { m.base.OnReload(cb) }
func (m *serverTestMeta) CloseSession() error              { m.pool.closes.Add(1); return nil }
func (m *serverTestMeta) Shutdown() error                  { m.pool.releases.Add(1); return nil }

func (p *serverTestPool) newMeta(_ context.Context, addr string, conf *Config) (Meta, error) {
	if addr != "db/volume" || !conf.existingSchemaOnly || conf.Sid != 0 || conf.DJTokenFile != "" {
		return nil, errors.New("invalid backend configuration")
	}
	b := &baseMeta{
		conf:         conf,
		msgCallbacks: &msgCallbacks{callbacks: make(map[uint32]MsgCallback)},
		en: &workerFormatEngine{format: Format{
			Name: "volume", UUID: "uuid", Storage: "s3", Bucket: "private", EnableACL: true, Shards: 2,
			SecretKey: "credential", AccessKey: "access", EncryptKey: "data-key", SessionToken: "sts",
		}},
	}
	return &serverTestMeta{namespaceMeta{base: b}, p}, nil
}

func serverRequest(s http.Handler, method, path, key string, data []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(data))
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.UnixAddr{Name: "test", Net: "unix"}))
	if key != "" {
		r.Header.Set("X-Djfs-Worker-Key", key)
	}
	out := httptest.NewRecorder()
	s.ServeHTTP(out, r)
	return out
}

type drainingMountSession struct {
	Meta
	closing, release chan struct{}
}

func (m *drainingMountSession) CloseSession() error {
	close(m.closing)
	<-m.release
	return nil
}

func TestDJFSMountServerDrainingHeartbeat(t *testing.T) {
	native := &drainingMountSession{closing: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(native.release) })
	defer release()
	w := &worker{native: native, init: workerInit{WorkerKey: "key"}, started: true, events: newEventQueue()}
	w.ctx, w.stop = context.WithCancel(t.Context())
	defer w.stop()
	w.operations, w.endOperations = context.WithCancel(w.ctx)
	h := mountWorkerHandler{w: w, lease: newWorkerLease(time.Minute)}
	result := make(chan int, 1)
	go func() {
		result <- serverRequest(h, "POST", "/Shutdown", "key", []byte{0x80, 0xc3}).Code
	}()
	select {
	case <-native.closing:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown never reached CloseSession")
	}
	for _, method := range []string{"HEAD", "PATCH"} {
		if out := serverRequest(h, method, "/worker-state", "key", nil); out.Code != 204 {
			t.Fatalf("%s detached the Console before shutdown completed: %d", method, out.Code)
		}
	}
	if out := serverRequest(h, "GET", "/worker-state", "key", nil); out.Code != 410 {
		t.Fatal("new attachment accepted during shutdown")
	}
	w.events.enqueue(event{Kind: "delete", Slice: 7})
	if out := serverRequest(h, "POST", "/NextEvent", "key", []byte{0x80, 0x00}); out.Code != 200 {
		t.Fatalf("final callback failed: %d", out.Code)
	}
	release()
	if code := <-result; code != 200 {
		t.Fatalf("shutdown returned %d", code)
	}
	for _, method := range []string{"HEAD", "PATCH"} {
		if out := serverRequest(h, method, "/worker-state", "key", nil); out.Code != 410 {
			t.Fatalf("%s revived a closed session: %d", method, out.Code)
		}
	}
}

func TestDJFSMountServerPrivateSettings(t *testing.T) {
	s := NewMountServer(t.Context(), 1)
	defer s.Close()
	p := &serverTestPool{}
	s.pool = p
	query := []byte(`{"Name":"volume","MetaURL":"postgres://db/volume"}`)
	for _, path := range []string{"/workers", "/settings"} {
		r := httptest.NewRequest("POST", path, bytes.NewReader(query))
		out := httptest.NewRecorder()
		s.ServeHTTP(out, r)
		if out.Code != 403 || serverRequest(s, "POST", path, "forwarded", query).Code != 403 {
			t.Fatalf("accepted untrusted configuration for %s", path)
		}
	}
	out := serverRequest(s, "POST", "/settings", "", query)
	var f Format
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &f) != nil || f.UUID != "uuid" || !f.EnableACL || f.Shards != 2 {
		t.Fatal("missing private volume settings")
	}
	for _, field := range []string{"AccessKey", "SecretKey", "SessionToken", "EncryptKey"} {
		if strings.Contains(out.Body.String(), field) {
			t.Errorf("private volume settings exposed %s", field)
		}
	}
	if !s.Idle() || p.releases.Load() != 1 || p.closes.Load() != 0 {
		t.Fatal("volume inspection retained a native session")
	}
}

func TestDJFSMountServerIsolation(t *testing.T) {
	s := NewMountServer(t.Context(), 1)
	defer s.Close()
	p := &serverTestPool{}
	s.pool = p
	conf := workerInit{
		Name: "volume", UUID: "uuid", Storage: "s3", Bucket: "private", Shards: 2,
		MetaURL: "postgres://db/volume", Config: Config{Sid: 999, DJTokenFile: "client-only"},
	}
	before := TrashName
	const mounts = 1000
	var wg sync.WaitGroup
	for i := range mounts {
		wg.Go(func() {
			init := conf
			init.WorkerKey = fmt.Sprint(i)
			init.Config.DJPrefixInternal = i%2 == 0
			data, err := json.Marshal(init)
			if err != nil || serverRequest(s, "POST", "/workers", "", data).Code != 201 {
				t.Errorf("failed to open mount %d", i)
				return
			}
			if serverRequest(s, "POST", "/NewSession", init.WorkerKey, []byte{0x80, 0xc3}).Code != 200 {
				t.Errorf("failed to activate mount %d", i)
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	if s.Idle() || TrashName != before {
		t.Fatal("mount server lost active sessions or modified the process namespace")
	}
	conf.WorkerKey = "1"
	data, _ := json.Marshal(conf)
	if serverRequest(s, "POST", "/workers", "", data).Code != 409 || serverRequest(s, "HEAD", "/worker-state", "absent", nil).Code != 410 {
		t.Fatal("wrong duplicate or unknown worker response")
	}
	s.mu.Lock()
	a, b := s.workers["0"].w, s.workers["1"].w
	s.mu.Unlock()
	if a.native.getBase().trashName() != ".jfs.trash" || b.native.getBase().trashName() != ".trash" {
		t.Fatal("prefix-internal leaked across sessions")
	}
	if serverRequest(s, "POST", "/Shutdown", "1", nil).Code != 400 || b.closing.Load() || b.operations.Err() != nil {
		t.Fatal("malformed shutdown stopped a live session")
	}
	// A reformatted volume must retire its original worker in the shared process.
	db := a.native.getBase().en.(*workerFormatEngine)
	db.mu.Lock()
	db.format.UUID = "different"
	db.mu.Unlock()
	a.native.getBase().reloadFormat()
	if a.ctx.Err() == nil || b.ctx.Err() != nil || serverRequest(s, "HEAD", "/worker-state", "1", nil).Code != 204 {
		t.Fatal("volume invalidation affected another mount")
	}
	if serverRequest(s, "DELETE", "/worker-state", "1", nil).Code != 204 {
		t.Fatal("failed to revoke a single mount")
	}
	s.Close()
	if !s.Idle() || p.closes.Load() != mounts || p.releases.Load() != mounts {
		t.Fatalf("native closes=%d releases=%d for %d sessions", p.closes.Load(), p.releases.Load(), mounts)
	}
}

type deleteTestEngine struct {
	engine
	removed chan uint64
}

func (*deleteTestEngine) cacheACLs(Context) error { return nil }
func (*deleteTestEngine) doFlushStats()           {}
func (e *deleteTestEngine) doDeleteSlice(id uint64, _ uint32) error {
	e.removed <- id
	return nil
}

func TestDJFSMountLazyDeleteQueue(t *testing.T) {
	const count = 32
	e := &deleteTestEngine{removed: make(chan uint64, count+2)}
	conf := DefaultConf()
	conf.MaxDeletes, conf.NoBGJob, conf.Heartbeat = 1, true, 10*time.Minute
	b := newBaseMeta("remote", conf)
	defer b.of.close()
	b.mountStop, b.en = func() {}, e
	b.setFormat(&Format{})
	blocked, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	b.OnMsg(DeleteSlice, func(args ...any) error {
		switch args[0].(uint64) {
		case count + 1:
			return errors.New("storage unavailable")
		case count + 2:
			close(blocked)
			<-release
		}
		return nil
	})
	if err := b.NewSession(false); err != nil {
		t.Fatal(err)
	}
	defer b.sessCtx.Cancel()
	if b.dslices != nil || b.mountDeletes != nil {
		t.Fatal("allocated delete queue before the first delete")
	}
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() { b.deleteSlice(uint64(i+1), 1) })
	}
	wg.Wait()
	seen := make(map[uint64]bool)
	for range count {
		select {
		case id := <-e.removed:
			seen[id] = true
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent first delete lost an operation")
		}
	}
	if len(seen) != count {
		t.Fatal("concurrent first delete repeated an operation")
	}
	b.deleteSlice(count+1, 1)
	b.deleteSlice(count+2, 1)
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("delete worker stopped after a storage error")
	}
	if len(e.removed) != 0 {
		t.Fatal("failed storage operation deleted its metadata")
	}
	for i := range 10240 {
		b.deleteSlice(uint64(i+count+3), 1)
	}
	b.dSliceMu.Lock()
	active, pending := b.mountDeletes.active, len(b.mountDeletes.pending)
	b.dSliceMu.Unlock()
	if active != 1 || pending != 10240 {
		t.Fatalf("active=%d pending=%d", active, pending)
	}
	sent := make(chan struct{})
	go func() { b.deleteSlice(99999, 1); close(sent) }()
	select {
	case <-sent:
		t.Fatal("full queue did not block the sender")
	case <-time.After(10 * time.Millisecond):
	}
	closed := make(chan error, 1)
	go func() { closed <- b.CloseSession() }()
	select {
	case <-sent:
	case <-time.After(3 * time.Second):
		t.Fatal("close failed to release a sender blocked by the full queue")
	}
	unblock()
	select {
	case err := <-closed:
		if err != nil || b.dslices != nil || b.mountDeletes != nil {
			t.Fatalf("delete queue survived close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("session did not join the delete workers")
	}
}

func TestDJFSMountDeleteLimits(t *testing.T) {
	for _, limit := range []int{-1, 0, 2, math.MaxInt} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			e := &deleteTestEngine{removed: make(chan uint64, 3)}
			conf := DefaultConf()
			conf.MaxDeletes, conf.NoBGJob = limit, true
			b := newBaseMeta("remote", conf)
			defer b.of.close()
			b.mountStop, b.en = func() {}, e
			b.setFormat(&Format{})
			if err := b.NewSession(false); err != nil {
				t.Fatal(err)
			}
			defer b.CloseSession()
			started, release := make(chan struct{}, 3), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			b.OnMsg(DeleteSlice, func(...any) error {
				started <- struct{}{}
				if limit > 0 {
					<-release
				}
				return nil
			})
			for id := range 3 {
				b.deleteSlice(uint64(id+1), 1)
			}
			if limit <= 0 {
				if b.mountDeletes != nil || limit == 0 && len(started) != 0 || limit < 0 && len(e.removed) != 3 {
					t.Fatal("changed native disabled or synchronous delete behavior")
				}
				return
			}
			for range min(limit, 3) {
				select {
				case <-started:
				case <-time.After(3 * time.Second):
					t.Fatal("delete never reached the configured concurrency")
				}
			}
			b.dSliceMu.Lock()
			active, pending := b.mountDeletes.active, len(b.mountDeletes.pending)
			b.dSliceMu.Unlock()
			if active != min(limit, 3) || pending != 3-active {
				t.Fatalf("active=%d pending=%d for MaxDeletes=%d", active, pending, limit)
			}
			unblock()
			for range 3 {
				select {
				case <-e.removed:
				case <-time.After(3 * time.Second):
					t.Fatal("queued delete did not complete")
				}
			}
		})
	}
}

type slowMountReads struct {
	engine
	release  chan struct{}
	finished atomic.Int32
}

func (e *slowMountReads) getCounter(string) (int64, error) {
	<-e.release
	e.finished.Add(1)
	return 123, nil
}

func (e *slowMountReads) doGetAttr(Context, Ino, *Attr) syscall.Errno {
	<-e.release
	e.finished.Add(1)
	return syscall.EIO
}

func TestDJFSMountTimedOutReads(t *testing.T) {
	e := &slowMountReads{release: make(chan struct{})}
	b := newBaseMeta("remote", DefaultConf())
	defer b.of.close()
	b.mountStop, b.en = func() {}, e
	b.setFormat(&Format{})
	ctx := Background()
	defer ctx.Cancel()
	var requests sync.WaitGroup
	requests.Go(func() {
		var attr Attr
		if st := b.GetAttr(ctx, RootInode, &attr); st != 0 || attr.Typ != TypeDirectory {
			t.Error("lost native root fallback on timeout")
		}
	})
	requests.Go(func() {
		var total, avail, used, free uint64
		if st := b.statRootFs(ctx, &total, &avail, &used, &free); st != 0 || used != 0 {
			t.Error("lost native statistics fallback on timeout")
		}
	})
	requests.Wait()
	// A timed-out SQL call can finish after another request or a close.
	// All three reads must release their references before the pool closes.
	time.AfterFunc(10*time.Millisecond, func() { close(e.release) })
	b.sessWG.Wait()
	if e.finished.Load() != 3 {
		t.Fatal("released SQL pool before the outstanding reads completed")
	}
	// Shared metrics resolve the current mount root concurrently with Chroot.
	requests.Go(func() {
		for i := range 1000 {
			b.chroot(Ino(i + 1))
		}
	})
	requests.Go(func() {
		for range 1000 {
			_ = b.checkRoot(RootInode)
		}
	})
	requests.Wait()
}

type blockingOpenPool struct {
	serverTestPool
	entered chan struct{}
	release chan struct{}
}

func (p *blockingOpenPool) newMeta(ctx context.Context, addr string, conf *Config) (Meta, error) {
	p.entered <- struct{}{}
	select {
	case <-p.release:
		return p.serverTestPool.newMeta(ctx, addr, conf)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestDJFSMountAdmission(t *testing.T) {
	s := NewMountServer(t.Context(), 1)
	p := &blockingOpenPool{entered: make(chan struct{}, 2), release: make(chan struct{})}
	s.pool = p
	defer s.Close()
	done := make(chan int, 1)
	query := []byte(`{"MetaURL":"postgres://db/volume","Name":"volume"}`)
	go func() { done <- serverRequest(s, "POST", "/settings", "", query).Code }()
	select {
	case <-p.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first settings request did not reach the database")
	}
	req := httptest.NewRequest("POST", "/settings", bytes.NewReader(query))
	ctx, cancel := context.WithTimeout(req.Context(), 50*time.Millisecond)
	defer cancel()
	req = req.WithContext(context.WithValue(ctx, http.LocalAddrContextKey, &net.UnixAddr{Net: "unix"}))
	out := httptest.NewRecorder()
	s.ServeHTTP(out, req)
	if out.Code != http.StatusServiceUnavailable || len(p.entered) != 0 {
		t.Fatalf("canceled request entered the database: HTTP %d, entries %d", out.Code, len(p.entered))
	}
	close(p.release)
	if status := <-done; status != http.StatusOK {
		t.Fatalf("first settings response: %d", status)
	}
	if status := serverRequest(s, "POST", "/settings", "", query).Code; status != http.StatusOK {
		t.Fatalf("admission after release: %d", status)
	}
}
