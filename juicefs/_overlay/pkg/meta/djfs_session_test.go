package meta

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestDJFSEventPollRetriesAndDuplicateAcknowledgements(t *testing.T) {
	w := &worker{ctx: t.Context(), events: newEventQueue()}
	site := httptest.NewServer(w)
	defer site.Close()
	m := &rpcMeta{endpoint: site.URL + "/", client: site.Client(), ctx: t.Context()}
	emitted := make(chan error, 1)
	go func() { emitted <- w.emit(event{Kind: "delete", Slice: 42}) }()
	var first, again event
	if err := m.call(t.Context(), "NextEvent", uint64(0), &first); err != nil {
		t.Fatal(err)
	}
	// The caller never saw the first response and repeats the last known cursor.
	if err := m.call(t.Context(), "NextEvent", uint64(0), &again); err != nil || first.ID == 0 || again.ID != first.ID || again.Slice != 42 {
		t.Fatalf("event lost across polls: %v", err)
	}
	for range 2 {
		var ack bool
		if err := m.call(t.Context(), "EventResult", eventResult{first.ID, true}, &ack); err != nil || !ack {
			t.Fatalf("event acknowledgement failed: %v", err)
		}
	}
	select {
	case err := <-emitted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not acknowledge completed event")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ev := w.events.next(ctx, first.ID, false); ev.ID != 0 {
		t.Fatal("completed event was delivered again")
	}
}

type drainingMeta struct {
	Meta
	reading, finished chan struct{}
	cleaned           atomic.Bool
}

func (n *drainingMeta) GetAttr(ctx Context, _ Ino, _ *Attr) syscall.Errno {
	close(n.reading)
	<-ctx.Done()
	close(n.finished)
	return syscall.EINTR
}
func (n *drainingMeta) CloseSession() error {
	select {
	case <-n.finished:
		n.cleaned.Store(true)
		return nil
	default:
		return errors.New("closed before native operations finished")
	}
}

func TestDJFSShutdownDrainsOperationsBeforeDeletingSession(t *testing.T) {
	n := &drainingMeta{reading: make(chan struct{}), finished: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &worker{native: n, started: true, ctx: t.Context(), operations: ctx, endOperations: cancel}
	site := httptest.NewServer(w)
	defer site.Close()
	clientCtx, stop := context.WithCancel(t.Context())
	defer stop()
	m := &rpcMeta{ctx: clientCtx, cancel: stop, endpoint: site.URL + "/", client: site.Client()}
	done := make(chan syscall.Errno, 1)
	go func() { done <- m.GetAttr(Background(), 1, &Attr{}) }()
	select {
	case <-n.reading:
	case <-time.After(time.Second):
		t.Fatal("metadata operation did not begin")
	}
	if err := m.Shutdown(); err != nil || !n.cleaned.Load() {
		t.Fatalf("shutdown failed to drain native operations: %v", err)
	}
	if st := <-done; st != syscall.EINTR {
		t.Fatalf("unexpected locked operation result: %s", st)
	}
	var result bool
	other := &rpcMeta{ctx: t.Context(), endpoint: site.URL + "/", client: site.Client()}
	if err := other.call(t.Context(), "FlushSession", true, &result); !terminalMountError(err) {
		t.Fatalf("closed session accepted metadata request: %v", err)
	}
}

type handoffMeta struct {
	Meta
	base   baseMeta
	format Format
}

func (n *handoffMeta) getBase() *baseMeta { return &n.base }
func (n *handoffMeta) GetFormat() Format  { return n.format }
func TestDJFSHandoffIsRetryableAndExclusive(t *testing.T) {
	n := &handoffMeta{format: Format{Name: "demo", UUID: "test-uuid", Storage: "s3", Bucket: "https://storage/bucket"}}
	w := &worker{native: n, events: newEventQueue(), handoff: 42, init: workerInit{Name: "demo", Storage: "s3", UUID: "test-uuid", Bucket: n.format.Bucket, ClientBucket: n.format.Bucket}}
	claim := func(key string) int {
		req := httptest.NewRequest(http.MethodPut, "http://worker/volume-format", nil)
		req.Header.Set("X-Djfs-Sid", "42")
		req.Header.Set("X-Djfs-Resume-Key", key)
		out := httptest.NewRecorder()
		w.ServeHTTP(out, req)
		if out.Code == 200 {
			var f Format
			if err := json.Unmarshal(out.Body.Bytes(), &f); err != nil || f.UUID != w.init.UUID {
				t.Fatal("invalid public format")
			}
		}
		return out.Code
	}
	n.format.Name = "wrong-volume"
	if claim("one") != 409 {
		t.Fatal("identity mismatch accepted")
	}
	n.format.Name = "demo"
	if claim("one") != 200 || claim("one") != 200 || claim("two") != 409 {
		t.Fatal("failed or retried handshake consumed another process's ticket")
	}
}

func TestDJFSHandoffLeavesUnconfirmedObjectResultsToNative(t *testing.T) {
	queue := newEventQueue()
	issued := queue.enqueue(event{Kind: "compact", Slice: 7})
	undispatched := queue.enqueue(event{Kind: "delete", Slice: 8})
	if queue.next(t.Context(), 0, false).ID != issued.ID {
		t.Fatal("unexpected callback order")
	}
	queue.handoff(nil)
	if <-issued.done {
		t.Fatal("reported success for unconfirmed compaction")
	}
	if ev := queue.next(t.Context(), 0, false); ev.ID != undispatched.ID {
		t.Fatal("replacement replayed an uncertain operation")
	}
}

type sessionRecordingMeta struct {
	Meta
	base  baseMeta
	calls atomic.Int32
}

func (m *sessionRecordingMeta) getBase() *baseMeta { return &m.base }
func (m *sessionRecordingMeta) NewSession(bool) error {
	m.calls.Add(1)
	m.base.conf.Sid = 321
	return nil
}
func (*sessionRecordingMeta) InitMetrics(prometheus.Registerer)       {}
func (*sessionRecordingMeta) InitSharedMetrics(prometheus.Registerer) {}

func TestDJFSLostNewSessionResponseRetainsNativeSession(t *testing.T) {
	native := &sessionRecordingMeta{}
	native.base.conf = DefaultConf()
	operations, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &worker{native: native, ctx: t.Context(), operations: operations, events: newEventQueue()}
	var requests atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/NewSession" && requests.Add(1) == 1 {
			w.ServeHTTP(httptest.NewRecorder(), r)
			return // HTTP 200 with a lost response body
		}
		w.ServeHTTP(out, r)
	}))
	defer site.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	m := &rpcMeta{ctx: ctx, cancel: stop, conf: DefaultConf(), endpoint: site.URL + "/", client: site.Client()}
	if err := m.NewSession(true); err != nil {
		t.Fatal(err)
	}
	if err := m.NewSession(true); err != nil || requests.Load() != 2 || native.calls.Load() != 1 || m.conf.Sid != 321 {
		t.Fatalf("native calls=%d, requests=%d, SID=%d, err=%v", native.calls.Load(), requests.Load(), m.conf.Sid, err)
	}
	if m.NewSession(false) == nil {
		t.Fatal("accepted incompatible session recording mode")
	}
}

func TestDJFSReloadPublicationAndHandoff(t *testing.T) {
	q := newEventQueue()
	original := &Format{Capacity: 10}
	q.enqueue(event{Kind: "reload", Format: &Format{Capacity: 20}})
	q.enqueue(event{Kind: "reload", Format: &Format{Capacity: 30}})
	ev := q.next(t.Context(), 0, false)
	if ev.Format.Capacity != 30 || len(q.pending) != 1 {
		t.Fatal("waiting client did not receive the latest format")
	}
	m := &rpcMeta{format: original}
	m.OnReload(func(f *Format) {
		if m.GetFormat().Capacity != 10 {
			t.Fatal("published before callbacks")
		}
		f.Capacity = 40
	})
	m.OnReload(func(f *Format) {
		if f.Capacity != 40 {
			t.Fatal("callback lost preceding override")
		}
	})
	if !m.handleEvent(ev) || m.GetFormat().Capacity != 30 {
		t.Fatal("stored format contains a client override")
	}
	q.enqueue(event{Kind: "reload", Format: &Format{Capacity: 50}})
	q.enqueue(event{Kind: "delete", Slice: 42})
	if f := q.handoff(original); f.Capacity != 50 {
		t.Fatal("handoff returned format older than the queued notification")
	}
	if next := q.next(t.Context(), 0, false); next.Kind != "delete" || next.Slice != 42 {
		t.Fatal("new client would replay a format older than its handshake")
	}
}

type checkingQuotaMeta struct{ Meta }

func (*checkingQuotaMeta) HandleQuota(_ Context, cmd uint8, key string, typ uint32, qs map[string]*Quota, strict, repair, create bool) error {
	if cmd != QuotaCheck || typ != DirQuotaType || !strict || repair || create {
		return errors.New("incorrect native quota check")
	}
	qs[key] = &Quota{UsedInodes: 12}
	return nil
}
func TestDJFSStrictReadOnlyQuotaCheck(t *testing.T) {
	m := parityClient(t, &checkingQuotaMeta{}, false)
	quotas := map[string]*Quota{}
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	if err := m.HandleQuota(ctx, QuotaCheck, "/dir", DirQuotaType, quotas, true, false, false); err != nil || quotas["/dir"].UsedInodes != 12 {
		t.Fatal("strict quota check failed", err)
	}
	if err := m.HandleQuota(ctx, QuotaCheck, "/dir", DirQuotaType, quotas, true, true, false); err != syscall.ENOTSUP {
		t.Fatal("read-only quota check accepted repair")
	}
}

type dumpSnapshotMeta struct {
	Meta
	active  atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (m *dumpSnapshotMeta) DumpMeta(w io.Writer, _ Ino, _ int, _ bool, _ bool, _ bool) error {
	if m.active.Add(1) != 1 {
		return errors.New("another dump is using this snapshot")
	}
	defer m.active.Add(-1)
	m.entered <- struct{}{}
	<-m.release
	_, err := io.WriteString(w, "{}")
	return err
}
func TestDJFSConcurrentDumpsUseSeparateNativeSnapshots(t *testing.T) {
	native := &dumpSnapshotMeta{entered: make(chan struct{}, 2), release: make(chan struct{}, 2)}
	op, stop := context.WithCancel(t.Context())
	defer stop()
	w := &worker{ctx: t.Context(), operations: op, native: native}
	received := make(chan struct{}, 2)
	site := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		received <- struct{}{}
		w.ServeHTTP(out, r)
	}))
	defer site.Close()
	m := &rpcMeta{ctx: t.Context(), endpoint: site.URL + "/", client: site.Client()}
	if m.DumpMeta(io.Discard, 0, 1, true, false, false) != syscall.ENOTSUP {
		t.Fatal("accepted keepSecret")
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- m.DumpMeta(io.Discard, 0, 2, false, true, false) }()
	}
	<-received
	<-received
	<-native.entered
	native.release <- struct{}{}
	native.release <- struct{}{}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestDJFSTerminalFailurePreservesFilesystemError(t *testing.T) {
	for _, tc := range []struct {
		status int
		errno  syscall.Errno
	}{{http.StatusGone, syscall.ESTALE}, {http.StatusUnauthorized, syscall.EACCES}} {
		var calls atomic.Int32
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Error(w, "session unavailable", tc.status)
		}))
		ctx, terminate := context.WithCancelCause(t.Context())
		m := &rpcMeta{ctx: ctx, terminate: terminate, id: "id/", endpoint: site.URL + "/", client: site.Client()}
		for range 2 {
			if st := m.GetAttr(Background(), 1, &Attr{}); st != tc.errno {
				t.Fatalf("HTTP %d returned %s", tc.status, st)
			}
		}
		site.Close()
		if calls.Load() != 1 {
			t.Fatalf("sent %d requests to expired session", calls.Load())
		}
	}
}

type updatingSessionEngine struct {
	engine
	updates int
}

func (e *updatingSessionEngine) doNewSession(_ []byte, update bool) error {
	e.updates++
	if !update || e.updates == 1 {
		return errors.New("failed session update")
	}
	return nil
}

func TestDJFSHandoffUpdatesSessionInfoOnce(t *testing.T) {
	native := &handoffMeta{format: Format{Name: "demo", UUID: "uuid", Storage: "s3", Bucket: "bucket"}}
	engine := &updatingSessionEngine{}
	native.base.en = engine
	w := &worker{native: native, handoff: 45, events: newEventQueue(), init: workerInit{Name: "demo", UUID: "uuid", Storage: "s3", Bucket: "bucket", ClientBucket: "client-bucket"}}
	request := func() int {
		req := httptest.NewRequest(http.MethodPut, "/volume-format", strings.NewReader(`{"ProcessID":1234,"HostName":"replacement","Version":"1.4.2","MountTime":"2026-01-04T00:00:00Z"}`))
		req.Header.Set("X-Djfs-Sid", "45")
		req.Header.Set("X-Djfs-Resume-Key", "retry")
		out := httptest.NewRecorder()
		w.ServeHTTP(out, req)
		return out.Code
	}
	if request() != 502 || request() != 200 || request() != 200 || engine.updates != 2 {
		t.Fatalf("handoff used %d database updates", engine.updates)
	}
	var info SessionInfo
	if err := json.Unmarshal(native.base.currentSessionInfo(), &info); err != nil || info.ProcessID != 1234 || info.HostName != "replacement" || info.MountTime.IsZero() {
		t.Fatal("native heartbeat retained old session information", err)
	}
}

func TestDJFSSlowReloadKeepsPollingAndOrdersCallbacks(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	w := &worker{ctx: ctx, events: newEventQueue()}
	w.events.enqueue(event{Kind: "reload", Format: &Format{Capacity: 2}})
	removed := w.events.enqueue(event{Kind: "delete", Slice: 14})
	var polls atomic.Int32
	renewed := make(chan struct{})
	site := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/NextEvent" && polls.Add(1) == 3 {
			close(renewed)
		}
		w.ServeHTTP(out, r)
	}))
	defer site.Close()
	defer cancel()
	m := &rpcMeta{ctx: ctx, cancel: cancel, endpoint: site.URL + "/", client: site.Client(), format: &Format{Capacity: 1}, callbacks: make(map[uint32]MsgCallback)}
	release := make(chan struct{})
	defer close(release)
	m.OnReload(func(*Format) { <-release })
	m.OnMsg(DeleteSlice, func(...any) error {
		if m.GetFormat().Capacity != 2 {
			return errors.New("callback used previous format")
		}
		return nil
	})
	go m.events()
	select {
	case <-renewed:
	case <-time.After(2 * time.Second):
		t.Fatal("polling stopped during slow reload")
	}
	release <- struct{}{}
	select {
	case ok := <-removed.done:
		if !ok {
			t.Fatal("slice callback ran before reload completion")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slice callback did not complete")
	}
}

func TestDJFSMetadataRequestLimits(t *testing.T) {
	var requests atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
	}))
	defer site.Close()
	m := &rpcMeta{ctx: t.Context(), endpoint: site.URL + "/", client: site.Client()}
	ctx := WrapContext(t.Context())
	defer ctx.Cancel()
	large := make([]byte, maxMountRequestSize)
	if st := m.SetXattr(ctx, 1, "field", large, 0); st != syscall.E2BIG || requests.Load() != 0 {
		t.Fatalf("oversized client request status=%v requests=%d", st, requests.Load())
	}
	if st := m.SetXattr(ctx, 1, "field", nil, 0); st != syscall.E2BIG || requests.Load() != 1 {
		t.Fatalf("server limit status=%v requests=%d", st, requests.Load())
	}
	for _, length := range []int64{8, 9, -1} {
		body := "12345678"
		if length != 8 {
			body += "9"
		}
		req := httptest.NewRequest(http.MethodPost, "/BatchUnlink", strings.NewReader(body))
		req.ContentLength = length
		out := httptest.NewRecorder()
		_, ok := mountRequestBody(out, req, 8)
		if ok != (length == 8) || (!ok && out.Code != http.StatusRequestEntityTooLarge) {
			t.Fatalf("body size %d, header %d, accepted=%t, HTTP %d", len(body), length, ok, out.Code)
		}
	}
}
