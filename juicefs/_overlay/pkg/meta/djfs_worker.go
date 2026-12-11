package meta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

type workerInit struct {
	Socket, WorkerKey, MetaURL, UUID, Name, Storage, ClientBucket, Bucket string
	Config                                                                Config
	Shards                                                                int
	ReadOnly                                                              bool
	Info                                                                  SessionInfo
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
	dumpMu        sync.Mutex
	closing       atomic.Bool
	operations    context.Context
	endOperations context.CancelFunc
	metrics       workerMetrics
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
func writeValue(w http.ResponseWriter, v any) { _ = msgpack.NewEncoder(w).Encode(v) }
func serveTyped[A, R any](w http.ResponseWriter, r *http.Request, fn func(A) R) bool {
	var arg A
	if decode(r, &arg) != nil {
		http.Error(w, "invalid operation parameters", 400)
		return true
	}
	writeValue(w, fn(arg))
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

// ServeMountWorker accepts a private bootstrap on stdin, then serves its native
// session from the Unix socket independently of the launching Console.
func ServeMountWorker() error {
	// Startup can outlive a crashed launcher while the driver is connecting.
	starting := time.AfterFunc(45*time.Second, func() { os.Exit(1) })
	defer starting.Stop()
	init := workerInit{Config: *DefaultConf()}
	if err := json.NewDecoder(os.Stdin).Decode(&init); err != nil {
		return err
	}
	_ = os.Stdin.Close()
	if init.WorkerKey == "" {
		return errors.New("missing worker credential")
	}
	u, err := url.Parse(init.MetaURL)
	if err != nil || u.Scheme != "postgres" {
		return errors.New("expected PostgreSQL volume")
	}
	c := init.Config
	c.DJTokenFile = ""
	c.existingSchemaOnly = true
	c.mountBackupBucket = init.ClientBucket
	c.Sid = 0
	c.ReadOnly = c.ReadOnly || init.ReadOnly
	if c.DirStatFlushPeriod < 0 {
		return errors.New("invalid directory statistics interval")
	}
	c.SelfCheck()
	c.remoteInfo = &init.Info
	creator := metaDrivers["postgres"]
	if creator == nil {
		return errors.New("PostgreSQL metadata driver is not compiled into this JuiceFS binary")
	}
	native, err := creator("postgres", strings.TrimPrefix(init.MetaURL, "postgres://"), &c)
	if err != nil {
		return errors.New("cannot connect to volume database")
	}
	defer native.Shutdown()
	f, err := native.Load(true)
	if err != nil {
		return errors.New("cannot load volume format")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	operations, endOperations := context.WithCancel(ctx)
	defer endOperations()
	w := &worker{native: native, init: init, ctx: ctx, stop: stop, operations: operations, endOperations: endOperations, events: newEventQueue()}
	if _, err := w.publicFormat(f); err != nil {
		return err
	}
	listener, err := net.Listen("unix", init.Socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chmod(init.Socket, 0600); err != nil {
		return err
	}
	native.OnMsg(DeleteSlice, func(args ...any) error {
		return w.emit(event{Kind: "delete", Slice: args[0].(uint64), Size: args[1].(uint32)})
	})
	native.OnMsg(CompactChunk, func(args ...any) error {
		return w.emit(event{Kind: "compact", Slices: args[0].([]Slice), Slice: args[1].(uint64), Tier: args[2].(uint8)})
	})
	native.OnReload(func(f *Format) {
		v, e := w.publicFormat(f)
		if e != nil {
			stop()
			return
		}
		// This callback runs on the native session heartbeat goroutine.
		w.events.enqueue(event{Kind: "reload", Format: v})
	})
	lease := newWorkerLease(mountWorkerIdle)
	go lease.watch(ctx, stop)
	site := &http.Server{Handler: mountWorkerHandler{w, lease}, ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	// A lost database or an interrupted native job can delay the driver's
	// cleanup. Stop refreshing the SID even if native teardown cannot complete.
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		<-ctx.Done()
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
			os.Exit(1)
		case <-finished:
		}
	}()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if site.Shutdown(timeout) != nil {
			_ = site.Close()
		}
	}()
	if err = json.NewEncoder(os.Stdout).Encode(struct{ Protocol int }{1}); err != nil {
		return err
	}
	_ = os.Stdout.Close()
	starting.Stop()
	err = site.Serve(listener)
	stop()
	<-drained
	_ = w.closeNativeSession()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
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
	body, ok := mountRequestBody(out, r, maxMountRequestSize)
	if !ok {
		return
	}
	op := strings.TrimPrefix(r.URL.Path, "/")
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
	if r.Method == http.MethodPut && r.URL.Path == "/volume-format" {
		w.resume(out, r, body)
		return
	}
	dec := msgpack.NewDecoder(body)
	var who caller
	if dec.Decode(&who) != nil {
		http.Error(out, "invalid caller", 400)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), decoderKey{}, dec))
	if len(who.GIDs) == 0 {
		who.GIDs = []uint32{0}
	}
	if !callback && op != "Shutdown" {
		ctx, cancel := context.WithCancel(r.Context())
		detach := context.AfterFunc(w.operations, cancel)
		defer func() { detach(); cancel() }()
		r = r.WithContext(ctx)
	}
	base := WrapWithCancel(r.Context(), who.PID, who.UID, who.GIDs)
	defer base.Cancel()
	if who.OS != "" {
		base = base.WithValue(remoteOSKey{}, who.OS)
	}
	if who.Behavior != "" {
		base = base.WithValue(CtxKey("behavior"), who.Behavior)
	}
	ctx := workerContext{Context: base, permission: who.Check, primaryGroup: base.Gid()}
	if who.PrimaryGroup != nil {
		ctx.primaryGroup = *who.PrimaryGroup
	}
	if w.inspect(ctx, out, r, op) {
		return
	}
	if !callback && !w.started && op != "NewSession" && op != "Chroot" && op != "Shutdown" && op != "DumpMeta" {
		http.Error(out, "inactive mount session", 409)
		return
	}
	if dispatchMount(w.native, ctx, out, r, op) {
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
		// A private worker serves one mount. Match the name selected by
		// vfs.NewVFS after the mount has resolved its subdirectory.
		if w.init.Config.DJPrefixInternal {
			TrashName = ".jfs" + TrashName
		}
		if w.native.NewSession(record) != nil {
			// v1.4.2 may already have started background goroutines. The
			// foreground CLI exits on this error; retire this worker as well.
			w.closing.Store(true)
			w.stop()
			http.Error(out, "cannot start session", 502)
			return
		}
		w.metrics.init(w.native, !w.init.Config.NoBGJob)
		w.started, w.recorded = true, record
		writeValue(out, w.native.getBase().conf.Sid)
	case "Shutdown":
		if w.stop != nil {
			defer w.stop()
		}
		if w.started {
			err := w.native.CloseSession()
			w.started = false
			if err != nil {
				http.Error(out, "cannot close session", 502)
				return
			}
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
