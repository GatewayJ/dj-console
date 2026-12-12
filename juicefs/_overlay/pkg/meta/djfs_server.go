package meta

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type mountFactory interface {
	newMeta(context.Context, string, *Config) (Meta, error)
}

// MountServer owns the per-mount JuiceFS state behind a private Unix listener.
// Only the SQL connection pool is shared across mounts of the same database.
type MountServer struct {
	ctx        context.Context
	stop       context.CancelFunc
	pool       mountFactory
	openSlots  chan struct{}
	direct     *directReads
	limit      int
	operations operationSet
	volumes    map[string]*operationSet

	mu      sync.Mutex
	workers map[string]*mountWorkerHandler
	opening int
	running sync.WaitGroup
}

func NewMountServer(ctx context.Context, maxOpenConns int) *MountServer {
	ctx, stop := context.WithCancel(ctx)
	if maxOpenConns <= 0 {
		maxOpenConns = 32
	}
	return &MountServer{ctx: ctx, stop: stop, pool: newMountPool(maxOpenConns), openSlots: make(chan struct{}, maxOpenConns), workers: make(map[string]*mountWorkerHandler),
		limit: maxOpenConns, operations: operationSet{started: time.Now()}, volumes: make(map[string]*operationSet)}
}

func (s *MountServer) Idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opening == 0 && len(s.workers) == 0
}

func (s *MountServer) Close() {
	s.mu.Lock()
	s.stop()
	s.mu.Unlock()
	s.running.Wait()
}

func (s *MountServer) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/workers" || r.URL.Path == "/settings" || r.URL.Path == "/snapshot" {
		// The private Unix listener accepts configuration from its owner.
		// All forwarded mount operations carry a worker key, even if the
		// original caller tried to request a server control path.
		addr, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		if addr == nil || addr.Network() != "unix" || len(r.Header.Values("X-Djfs-Worker-Key")) != 0 {
			http.Error(out, "private metadata operation", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/snapshot" {
			if r.Method != http.MethodGet {
				http.Error(out, "GET required", http.StatusMethodNotAllowed)
				return
			}
			s.snapshot(out, r.URL.Query())
			return
		}
		if r.Method != http.MethodPost {
			http.Error(out, "POST required", http.StatusMethodNotAllowed)
			return
		}
		s.open(out, r)
		return
	}
	key := r.Header.Get("X-Djfs-Worker-Key")
	s.mu.Lock()
	h, ok := s.workers[key]
	s.mu.Unlock()
	if !ok {
		http.Error(out, "mount session unavailable", http.StatusGone)
		return
	}
	if h == nil {
		http.Error(out, "mount session is opening", http.StatusServiceUnavailable)
		return
	}
	h.ServeHTTP(out, r)
}

func (s *MountServer) open(out http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		http.Error(out, "metadata server stopping", http.StatusServiceUnavailable)
		return
	}
	s.running.Add(1)
	s.opening++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.opening--
		s.mu.Unlock()
		s.running.Done()
	}()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	detach := context.AfterFunc(s.ctx, cancel)
	defer detach()
	// Opening a group of mounts must leave existing session RPCs free to run.
	select {
	case s.openSlots <- struct{}{}:
		defer func() { <-s.openSlots }()
	case <-ctx.Done():
		http.Error(out, "mount startup canceled", http.StatusServiceUnavailable)
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(out, r.Body, 256<<10))
	if r.URL.Path == "/settings" {
		var query struct{ MetaURL, Name string }
		if dec.Decode(&query) != nil || query.Name == "" {
			http.Error(out, "invalid settings query", 400)
			return
		}
		s.settings(ctx, out, query.MetaURL, query.Name)
		return
	}
	init := workerInit{Config: *DefaultConf()}
	if dec.Decode(&init) != nil || init.WorkerKey == "" || len(init.WorkerKey) > 256 ||
		init.Config.DirStatFlushPeriod < 0 {
		http.Error(out, "invalid mount configuration", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	_, duplicate := s.workers[init.WorkerKey]
	if !duplicate {
		s.workers[init.WorkerKey] = nil
	}
	s.mu.Unlock()
	if duplicate {
		http.Error(out, "mount session already exists", http.StatusConflict)
		return
	}
	published := false
	defer func() {
		if !published {
			s.mu.Lock()
			delete(s.workers, init.WorkerKey)
			s.mu.Unlock()
		}
	}()
	conf := init.Config
	conf.Sid = 0
	conf.DJTokenFile = ""
	conf.ReadOnly = conf.ReadOnly || init.ReadOnly
	conf.mountBackupBucket = init.ClientBucket
	info := init.Info
	conf.remoteInfo = &info
	conf.SelfCheck()
	init.Config.Heartbeat = conf.Heartbeat
	native, err := s.openNative(ctx, init.MetaURL, &conf)
	if err != nil {
		http.Error(out, "cannot connect to mount database", http.StatusServiceUnavailable)
		return
	}
	w := newWorker(s.ctx, native, init)
	defer func() {
		if !published {
			w.stop()
			_ = native.Shutdown()
		}
	}()
	f, err := native.Load(true)
	if err != nil {
		http.Error(out, "cannot load volume format", http.StatusServiceUnavailable)
		return
	}
	if _, err := w.publicFormat(f); err != nil {
		http.Error(out, "invalid volume binding", http.StatusConflict)
		return
	}
	h := &mountWorkerHandler{w: w, lease: newWorkerLease(mountWorkerIdle), direct: s.direct}
	s.mu.Lock()
	if ctx.Err() == nil && w.ctx.Err() == nil {
		s.running.Add(1)
		s.attachActivity(w)
		s.workers[init.WorkerKey] = h
		published = true
	}
	s.mu.Unlock()
	if !published {
		http.Error(out, "mount startup canceled", http.StatusServiceUnavailable)
		return
	}
	go s.serveWorker(init.WorkerKey, h)
	out.WriteHeader(http.StatusCreated)
}

func (s *MountServer) serveWorker(key string, h *mountWorkerHandler) {
	defer s.running.Done()
	w := h.w
	h.lease.watch(w.ctx, w.stop)
	w.closing.Store(true)
	_ = w.closeNativeSession()
	_ = w.native.Shutdown()
	s.mu.Lock()
	s.detachActivity(w)
	delete(s.workers, key)
	s.mu.Unlock()
}

func (s *MountServer) openNative(ctx context.Context, metaURL string, conf *Config) (Meta, error) {
	u, err := url.Parse(metaURL)
	if err != nil || u.Scheme != "postgres" || !strings.HasPrefix(metaURL, "postgres://") {
		return nil, errors.New("expected PostgreSQL volume")
	}
	conf.existingSchemaOnly = true
	return s.pool.newMeta(ctx, strings.TrimPrefix(metaURL, "postgres://"), conf)
}

func (s *MountServer) settings(ctx context.Context, out http.ResponseWriter, addr, name string) {
	c := DefaultConf()
	c.ReadOnly, c.NoBGJob = true, true
	native, err := s.openNative(ctx, addr, c)
	if err != nil {
		http.Error(out, "cannot read volume setting", http.StatusServiceUnavailable)
		return
	}
	defer native.Shutdown()
	f, err := native.Load(false)
	if err != nil || f.Name != name || f.UUID == "" {
		http.Error(out, "volume identity unavailable", http.StatusConflict)
		return
	}
	out.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(out).Encode(struct {
		Name, UUID, Storage, Bucket          string
		Shards                               int
		EnableACL, ChangeLog, UserGroupQuota bool
		TrashDays                            int
		Capacity, Inodes                     uint64
		UploadLimit, DownloadLimit           int64
		MinClientVersion, MaxClientVersion   string
	}{
		Name: f.Name, UUID: f.UUID, Storage: f.Storage, Bucket: f.Bucket, Shards: f.Shards,
		EnableACL: f.EnableACL, ChangeLog: f.ChangeLog, UserGroupQuota: f.UserGroupQuota, TrashDays: f.TrashDays,
		Capacity: f.Capacity, Inodes: f.Inodes, UploadLimit: f.UploadLimit, DownloadLimit: f.DownloadLimit,
		MinClientVersion: f.MinClientVersion, MaxClientVersion: f.MaxClientVersion,
	})
}
