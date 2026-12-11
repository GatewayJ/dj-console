package meta

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/juicedata/juicefs/pkg/utils"
	"github.com/vmihailenco/msgpack/v5"
)

type workerInit struct {
	WorkerKey, MetaURL, UUID, Name, Storage, ClientBucket, Bucket string
	Config                                                        Config
	Shards                                                        int
	ReadOnly                                                      bool
	Info                                                          SessionInfo
}
type worker struct {
	native        Meta
	init          workerInit
	ctx           context.Context
	stop          context.CancelFunc
	sessionMu     sync.RWMutex
	handoff       uint64
	claimedBy     string
	claimedFormat *Format
	started       bool
	recorded      bool
	closeErr      error
	dumpMu        sync.Mutex
	closing       atomic.Bool
	operations    context.Context
	endOperations context.CancelFunc
	metrics       workerMetrics
	activity      workerActivity
	serial        atomic.Uint64
	dirs          sync.Map
	events        eventQueue
}
type workerContext struct {
	Context
	permission   bool
	primaryGroup uint32
}

func (c workerContext) Gid() uint32 { return c.primaryGroup }

func (c workerContext) CheckPermission() bool { return c.permission }

func (c workerContext) WithValue(k, v any) Context {
	c.Context = c.Context.WithValue(k, v)
	return c
}

type decoderKey struct{}

func decode(r *http.Request, arg any) error {
	return r.Context().Value(decoderKey{}).(*msgpack.Decoder).Decode(arg)
}

// A small attribute reply otherwise reaches net/http one field at a time.
// Keep the buffer bounded so a large readdir can still stream its results.
var mountWriters = sync.Pool{New: func() any { return bufio.NewWriter(nil) }}

func writeValue(w http.ResponseWriter, v any) {
	writeMountValue(w, v, false)
}

// A negotiated directory page has a fixed field order. Encoding the fields
// as arrays avoids repeating every attribute name for each directory entry.
func writeMountValue(w http.ResponseWriter, v any, asArray bool) {
	// The read stream already owns a complete response buffer for framing.
	if reply, ok := w.(*readResponse); ok {
		reply.failed = failedReply(v)
		enc := acquireMountEncoder(&reply.Buffer)
		enc.UseArrayEncodedStructs(reply.compact)
		if err := encodeReadResponse(enc, v, reply.compact); err != nil {
			reply.status = http.StatusInternalServerError
		}
		msgpack.PutEncoder(enc)
		return
	}
	if response, ok := w.(*observedReply); ok {
		response.failed = failedReply(v)
	}
	buf := mountWriters.Get().(*bufio.Writer)
	buf.Reset(w)
	enc := acquireMountEncoder(buf)
	enc.UseArrayEncodedStructs(asArray)
	if enc.Encode(v) == nil {
		_ = buf.Flush()
	}
	msgpack.PutEncoder(enc)
	buf.Reset(nil)
	mountWriters.Put(buf)
}

func decodeOperation(w http.ResponseWriter, dec *msgpack.Decoder, arg any) bool {
	if decodeMountValue(dec, arg) != nil {
		http.Error(w, "invalid operation parameters", 400)
		return false
	}
	return true
}

func serveTyped[A, R any](w http.ResponseWriter, r *http.Request, fn func(A) R) bool {
	var arg A
	if decodeOperation(w, r.Context().Value(decoderKey{}).(*msgpack.Decoder), &arg) {
		writeValue(w, fn(arg))
	}
	return true
}

func (w *worker) matchesFormat(f *Format) bool {
	return f.Name == w.init.Name && f.UUID == w.init.UUID && strings.EqualFold(f.Storage, w.init.Storage) &&
		(strings.EqualFold(f.Storage, "s3") || strings.EqualFold(f.Storage, "minio")) && f.Bucket == w.init.Bucket && f.Shards == w.init.Shards
}

func (w *worker) publicFormat(f *Format) (*Format, error) {
	if !w.matchesFormat(f) {
		return nil, errors.New("volume identity or S3 layout changed")
	}
	f = f.Clone()
	if err := f.Decrypt(); err != nil {
		return nil, errors.New("cannot decrypt volume format")
	}
	f.AccessKey = ""
	f.SecretKey = ""
	f.SessionToken = ""
	f.Bucket = w.init.ClientBucket
	return f, nil
}

// Preserve the original direct-client behavior while giving remote mounts a
// private root namespace and joining their background work on shutdown.
func (m *baseMeta) trashName() string {
	if m.mountTrash != "" {
		return m.mountTrash
	}
	return TrashName
}

func (m *baseMeta) runSessionTask(fn func()) {
	if m.mountStop == nil {
		go fn()
		return
	}
	m.sessWG.Go(fn)
}

// WithTimeout may return while the operation is still using the SQL pool.
// Keep the session's reference until the native operation has actually ended.
func (m *baseMeta) withSessionTimeout(ctx context.Context, fn func(context.Context) error, timeout time.Duration) error {
	if m.mountStop == nil {
		return utils.WithTimeout(ctx, fn, timeout)
	}
	m.sessWG.Add(1)
	return utils.WithTimeout(ctx, func(ctx context.Context) error {
		defer m.sessWG.Done()
		return fn(ctx)
	}, timeout)
}

func (m *baseMeta) sleepSession(ctx Context, d time.Duration) bool {
	if m.mountStop == nil || ctx == nil {
		utils.SleepWithJitter(d)
		return true
	}
	timer := time.NewTimer(utils.JitterIt(d))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func newWorker(parent context.Context, native Meta, init workerInit) *worker {
	ctx, stop := context.WithCancel(parent)
	operations, endOperations := context.WithCancel(ctx)
	init.MetaURL = ""
	w := &worker{native: native, init: init, ctx: ctx, stop: stop, operations: operations, endOperations: endOperations, events: newEventQueue()}
	base := native.getBase()
	base.mountStop = stop
	base.mountTrash = ".trash"
	native.OnMsg(DeleteSlice, func(args ...any) error {
		return w.emit(event{Kind: "delete", Slice: args[0].(uint64), Size: args[1].(uint32)})
	})
	native.OnMsg(CompactChunk, func(args ...any) error {
		return w.emit(event{Kind: "compact", Slices: args[0].([]Slice), Slice: args[1].(uint64), Tier: args[2].(uint8)})
	})
	native.OnReload(func(f *Format) {
		v, e := w.publicFormat(f)
		if e != nil {
			w.stop()
			return
		}
		// This callback runs on the native session heartbeat goroutine.
		w.events.enqueue(event{Kind: "reload", Format: v})
	})
	return w
}

type dumpArgs struct {
	Root            Ino
	Threads         int
	Fast, SkipTrash bool
}

func mountRequestBody(out http.ResponseWriter, r *http.Request, limit int64) (io.Reader, bool) {
	if r.ContentLength >= 0 && r.ContentLength <= limit {
		return r.Body, true
	}
	if r.ContentLength < 0 {
		// A chunked request must pass the size check before native mutation.
		data, err := io.ReadAll(http.MaxBytesReader(out, r.Body, limit))
		if err == nil {
			return bytes.NewReader(data), true
		}
		var sizeErr *http.MaxBytesError
		if !errors.As(err, &sizeErr) {
			http.Error(out, "incomplete metadata request", http.StatusBadRequest)
			return nil, false
		}
	}
	http.Error(out, "metadata request too large", http.StatusRequestEntityTooLarge)
	return nil, false
}

func (w *worker) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.URL.Path, "/")
	if w.activity.volume != nil {
		start := time.Now()
		w.activity.touch(start)
		if name := measuredOperations[op]; name != "" {
			response := &observedReply{ResponseWriter: out}
			out = response
			defer func() { w.activity.observe(name, start, response.failed) }()
		}
	}
	body, ok := mountRequestBody(out, r, maxMountRequestSize)
	if !ok {
		return
	}
	if r.Method == http.MethodPut && r.URL.Path == "/volume-format" {
		w.serveOperation(r.Context(), out, op, nil, r, body)
		return
	}
	dec := acquireMountDecoder(body)
	defer dec.release()
	w.serveOperation(r.Context(), out, op, dec.Decoder, r, nil)
}

// A read stream already delimits each request. Both transports share caller
// validation, session locking, cancellation and native dispatch. Only HTTP
// requests can reach the control, inspection and progress endpoints.
func (w *worker) serveOperation(parent context.Context, out http.ResponseWriter, op string, dec *msgpack.Decoder, r *http.Request, resumeBody io.Reader) {
	var who caller
	if dec != nil && decodeMountValue(dec, &who) != nil {
		http.Error(out, "invalid caller", 400)
		return
	}
	// Callback polls and replies must keep running while CloseSession drains
	// native slice deletion and compaction. Every metadata operation is drained
	// before native state is closed, including a blocking lock request.
	callback := op == "NextEvent" || op == "EventResult"
	if !callback {
		if op == "Shutdown" {
			w.closing.Store(true)
			w.endOperations()
		}
		switch op {
		case "NewSession", "Shutdown", "Chroot", "FlushSession", "volume-format":
			w.sessionMu.Lock()
			defer w.sessionMu.Unlock()
		default:
			w.sessionMu.RLock()
			defer w.sessionMu.RUnlock()
		}
		if op != "Shutdown" && w.closing.Load() {
			http.Error(out, "mount session closed", 410)
			return
		}
	}
	if dec == nil {
		w.resume(out, r, resumeBody)
		return
	}
	if len(who.GIDs) == 0 {
		who.GIDs = []uint32{0}
	}
	if who.OS != "" {
		parent = context.WithValue(parent, remoteOSKey{}, who.OS)
	}
	if who.Behavior != "" {
		parent = context.WithValue(parent, CtxKey("behavior"), who.Behavior)
	}
	base := WrapWithCancel(parent, who.PID, who.UID, who.GIDs)
	defer base.Cancel()
	// Stream cancellation is connected to operations once per connection.
	if r != nil && !callback && op != "Shutdown" {
		detach := context.AfterFunc(w.operations, base.Cancel)
		defer detach()
	}
	ctx := workerContext{Context: base, permission: who.Check, primaryGroup: base.Gid()}
	if who.PrimaryGroup != nil {
		ctx.primaryGroup = *who.PrimaryGroup
	}
	if r != nil {
		r = r.WithContext(context.WithValue(base, decoderKey{}, dec))
		if w.inspect(ctx, out, r, op) {
			return
		}
	}
	if !callback && !w.started && op != "NewSession" && op != "Chroot" && op != "Shutdown" && op != "DumpMeta" {
		http.Error(out, "inactive mount session", 409)
		return
	}
	if dispatchMount(w.native, ctx, out, dec, op) {
		return
	}
	if r == nil {
		http.Error(out, "invalid stream operation", http.StatusBadRequest)
		return
	}
	if dispatchProgress(w.native, ctx, out, r, op) {
		return
	}
	switch op {
	case "NewSession":
		var record bool
		if decode(r, &record) != nil || w.started && record != w.recorded {
			http.Error(out, "invalid session", 409)
			return
		}
		if w.started {
			writeValue(out, w.native.getBase().conf.Sid)
			return
		}
		// vfs.NewVFS selects the internal prefix after the initial Chroot.
		if w.init.Config.DJPrefixInternal {
			w.native.getBase().mountTrash = ".jfs.trash"
		}
		if w.native.NewSession(record) != nil {
			w.closing.Store(true)
			w.stop()
			http.Error(out, "cannot start session", 502)
			return
		}
		w.metrics.init(w.native, !w.init.Config.NoBGJob)
		w.started, w.recorded = true, record
		w.activity.sid.Store(w.native.getBase().conf.Sid)
		writeValue(out, w.native.getBase().conf.Sid)
	case "Shutdown":
		if w.stop != nil {
			defer w.stop()
		}
		if err := w.closeNativeSessionLocked(); err != nil {
			http.Error(out, "cannot close session", 502)
			return
		}
		writeValue(out, true)
	case "FlushSession":
		w.native.FlushSession()
		w.handoff = w.native.getBase().conf.Sid
		w.claimedBy, w.claimedFormat = "", nil
		out.Header().Set("X-Djfs-Handoff", strconv.FormatUint(w.handoff, 10))
		writeValue(out, true)
	case "Metrics":
		w.serveMetrics(out, r)
	case "ListLocks":
		w.listLocks(ctx, out, r)
	case "Directory":
		w.directory(ctx, out, r)
	case "NextEvent":
		w.events.serveNext(out, r)
	case "EventResult":
		var reply eventResult
		if decode(r, &reply) != nil {
			http.Error(out, "invalid event result", 400)
			return
		}
		w.events.finish(reply)
		writeValue(out, true)
	case "DumpMeta":
		var a dumpArgs
		if decode(r, &a) != nil || a.Threads < 1 || a.Threads > 256 {
			http.Error(out, "invalid dump options", 400)
			return
		}
		// dbMeta.DumpMeta keeps its snapshot on the metadata driver. A second
		// JSON dump on the same worker must wait for that snapshot's release.
		w.dumpMu.Lock()
		defer w.dumpMu.Unlock()
		if r.Context().Err() != nil {
			return
		}
		out.Header().Set("Trailer", "X-Djfs-Dump")
		if err := w.native.DumpMeta(out, a.Root, a.Threads, false, a.Fast, a.SkipTrash); err == nil {
			out.Header().Set("X-Djfs-Dump", "ok")
		}
	default:
		http.NotFound(out, r)
	}
}

func (w *worker) resume(out http.ResponseWriter, r *http.Request, body io.Reader) {
	sid, err := strconv.ParseUint(r.Header.Get("X-Djfs-Sid"), 10, 64)
	key := r.Header.Get("X-Djfs-Resume-Key")
	if err != nil || sid == 0 || sid != w.handoff || w.claimedBy != "" && w.claimedBy != key {
		http.Error(out, "mount session already resumed", 409)
		return
	}
	f := w.native.GetFormat()
	public, err := w.publicFormat(&f)
	if err != nil {
		http.Error(out, "volume format unavailable", 409)
		return
	}
	// FUSE restores open files, but recreates its directories on the first
	// readdir. Reclaim the old handlers exactly once for this replacement.
	if w.claimedBy == "" {
		var info *SessionInfo
		if r.ContentLength != 0 && json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&info) != nil {
			http.Error(out, "invalid replacement session info", 400)
			return
		}
		if info != nil {
			if err := w.updateSessionInfo(info); err != nil {
				http.Error(out, "cannot update replacement session", 502)
				return
			}
		}
		w.closeDirectories()
		public = w.events.handoff(public)
		if key == "" {
			w.handoff = 0
		} else {
			w.claimedBy, w.claimedFormat = key, public
		}
	} else {
		public = w.claimedFormat
	}
	_ = json.NewEncoder(out).Encode(public)
}

// Update the session row through the same engine method as a native client
// taking over its previous SID. The heartbeat also uses the cached JSON when
// recreating a session row after a transient database outage.
func (w *worker) updateSessionInfo(info *SessionInfo) error {
	encoded, err := json.Marshal(info)
	if err != nil {
		return err
	}
	b := w.native.getBase()
	b.sesMu.Lock()
	defer b.sesMu.Unlock()
	if err := b.en.doNewSession(encoded, true); err != nil {
		return err
	}
	b.sessionJSON.Store(encoded)
	return nil
}
