package meta

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type workerFormatEngine struct {
	engine
	mu     sync.Mutex
	format Format
	fail   bool
}

func (e *workerFormatEngine) doLoad() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fail {
		return nil, errors.New("database offline")
	}
	return json.Marshal(e.format)
}

func TestDJFSWorkerControlValidatesIdentityWithoutExtendingLease(t *testing.T) {
	f := Format{Name: "volume", UUID: "uuid", Storage: "s3", Bucket: "private-bucket", SecretKey: "db-format-key"}
	engine := &workerFormatEngine{format: f}
	native := &handoffMeta{format: f}
	native.base.en = engine
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	w := &worker{native: native, ctx: ctx, stop: stop, handoff: 27, init: workerInit{Name: "volume", UUID: "uuid", Storage: "s3", Bucket: "private-bucket", ClientBucket: "client-bucket", WorkerKey: "private-key"}}
	lease := newWorkerLease(time.Minute)
	h := mountWorkerHandler{w: w, lease: lease}
	request := func(method, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/worker-state", nil)
		r.Header.Set("X-Djfs-Worker-Key", key)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		return out
	}
	initial := lease.deadline
	if request("DELETE", "bad").Code != 401 || request("POST", "private-key").Code != 405 || request("HEAD", "private-key").Code != 204 {
		t.Fatal("unexpected private method or authentication result")
	}
	out := request("GET", "private-key")
	var state struct {
		Protocol int
		Format   Format
		Bucket   string
		Handoff  uint64
	}
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &state) != nil || state.Format.SecretKey != "" || state.Format.Bucket != "client-bucket" || state.Bucket != "private-bucket" || state.Handoff != 27 || state.Protocol != 1 {
		t.Fatal("worker state did not preserve the original, redacted binding")
	}
	if lease.deadline != initial {
		t.Fatal("monitor extended client lease")
	}
	engine.fail = true
	if request("GET", "private-key").Code != 503 || ctx.Err() != nil {
		t.Fatal("database outage retired mounted worker")
	}
	engine.fail = false
	if request("PATCH", "private-key").Code != 204 || !lease.deadline.After(initial) {
		t.Fatal("real client did not renew lease")
	}
	engine.format.UUID = "reformatted"
	if request("GET", "private-key").Code != 410 || ctx.Err() == nil {
		t.Fatal("changed PostgreSQL binding accepted")
	}
}

func TestDJFSWorkerLeaseExpiresAfterDisconnectedRequest(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	lease := newWorkerLease(20 * time.Millisecond)
	if !lease.begin() {
		t.Fatal("initial lease unavailable")
	}
	go lease.watch(ctx, stop)
	time.Sleep(2 * lease.idle)
	if ctx.Err() != nil {
		t.Fatal("worker expired during an active operation")
	}
	lease.end()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("worker outlived its disconnected client")
	}
	if lease.begin() {
		t.Fatal("expired SID became active again")
	}
}

type detachedTestMeta struct {
	Meta
	calls atomic.Int32
}

func (m *detachedTestMeta) CloseSession() error { m.calls.Add(1); return nil }

func TestDJFSWorkerRevocationClosesNativeSessionOnce(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	native := &detachedTestMeta{}
	w := &worker{ctx: ctx, stop: stop, native: native, started: true, init: workerInit{WorkerKey: "key"}}
	h := mountWorkerHandler{w: w, lease: newWorkerLease(time.Minute)}
	r := httptest.NewRequest(http.MethodDelete, "/worker-state", nil)
	r.Header.Set("X-Djfs-Worker-Key", "key")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code != 204 || w.closeNativeSession() != nil || native.calls.Load() != 1 || ctx.Err() == nil {
		t.Fatal("revocation failed to close the original SID")
	}
}
