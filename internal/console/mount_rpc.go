package console

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/storageiam"
	"juicefs-console/internal/volumename"
)

type mountSession struct {
	metrics      sessionMetrics
	shared       bool
	streamCancel [maxReadStreams]context.CancelFunc
	setting      jfsclient.Setting
	token        [32]byte
	storage      deployment.MountStorage
	access       storageiam.Access
	proxy        *httputil.ReverseProxy
	stateMu      sync.Mutex
	lastUsed     time.Time
	inFlight     int
	closed       bool
	process      context.Context
	handoff      atomic.Uint64
	configHash   [32]byte
	stop         context.CancelFunc
	probe        func(context.Context) error
}

// ReverseProxy uses a 32 KiB buffer even for a single attribute reply. Share
// idle buffers across mounts, keeping the standard copy size for long streams.
type mountCopyBuffer [32 << 10]byte
type mountBufferPool struct{ buffers sync.Pool }

var mountBuffers = mountBufferPool{buffers: sync.Pool{New: func() any { return new(mountCopyBuffer) }}}

func (p *mountBufferPool) Get() []byte  { return p.buffers.Get().(*mountCopyBuffer)[:] }
func (p *mountBufferPool) Put(b []byte) { p.buffers.Put((*mountCopyBuffer)(b)) }

func (s *server) mountToken(p filesystem.Profile, uuid string) (string, error) {
	state := s.records.MountTokens[mountTokenBinding(p, uuid)]
	if state.Revoked {
		return "", errMountTokenRevoked
	}
	key, err := os.ReadFile(s.stateConfig.KeyFile)
	if err != nil || len(key) != 32 {
		return "", errors.New("无法读取卷 Token 签发密钥")
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "dj-console/mount/v1\x00%s\x00%s\x00%s", p.Name, profileSchemaEndpoint(p), uuid)
	if state.Generation != "" {
		fmt.Fprintf(mac, "\x00generation\x00%s", state.Generation)
	}
	return uuid + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func rejectMountToken(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="djfs"`)
	http.Error(w, "invalid volume token", http.StatusUnauthorized)
}

// Caller holds configGate while reading the registered profile and signing key.
func (s *server) authenticateMount(w http.ResponseWriter, name, token string) (filesystem.Profile, string, bool) {
	p, err := s.lookup(name)
	uuid, _, valid := strings.Cut(token, ".")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		http.Error(w, "volume registration unavailable", http.StatusServiceUnavailable)
		return p, "", false
	}
	if err != nil || !valid || uuid == "" {
		rejectMountToken(w)
		return p, "", false
	}
	expected, err := s.mountToken(p, uuid)
	if errors.Is(err, errMountTokenRevoked) {
		rejectMountToken(w)
		return p, "", false
	}
	if err != nil {
		http.Error(w, "volume token signing key unavailable", http.StatusServiceUnavailable)
		return p, "", false
	}
	if !hmac.Equal([]byte(token), []byte(expected)) {
		rejectMountToken(w)
		return p, "", false
	}
	return p, uuid, true
}

func mountReconnecting(w http.ResponseWriter) {
	w.Header().Set("X-Djfs-Unsent", "1")
	http.Error(w, "mount session is reconnecting", http.StatusServiceUnavailable)
}

func (s *server) mountHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// The listener terminates TLS itself. A plaintext hop may never carry a token.
	if r.TLS == nil {
		http.Error(w, "HTTPS required", http.StatusUpgradeRequired)
		return
	}
	if (s.ctx != nil && s.ctx.Err() != nil) || !s.mounts.track() {
		w.Header().Set("X-Djfs-Unsent", "1")
		http.Error(w, "Console is restarting", http.StatusServiceUnavailable)
		return
	}
	defer s.mounts.workers.Done()
	name := r.PathValue("name")
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || len(token) > 256 || !volumename.ValidExisting(name) {
		rejectMountToken(w)
		return
	}
	if r.PathValue("id") == "" {
		s.configGate.RLock()
		defer s.configGate.RUnlock()
		p, uuid, ok := s.authenticateMount(w, name, token)
		if !ok {
			return
		}
		s.openMount(w, r, p, uuid, token)
		return
	}
	id := r.PathValue("id")
	found, ok := s.mounts.sessions.Load(id)
	if !ok {
		if pending, recovering := s.mounts.pending.Load(id); recovering {
			r := pending.(mountRecord)
			digest := sha256.Sum256([]byte(token))
			if r.Setting.Name != name || !hmac.Equal(r.Token[:], digest[:]) {
				rejectMountToken(w)
				return
			}
			mountReconnecting(w)
			return
		}
		// Recovery publishes the session before removing the pending entry.
		found, ok = s.mounts.sessions.Load(id)
		if !ok {
			if r.PathValue("op") == "recover" {
				s.configGate.RLock()
				_, _, valid := s.authenticateMount(w, name, token)
				s.configGate.RUnlock()
				if !valid {
					return
				}
			}
			http.Error(w, "mount session unavailable", 410)
			return
		}
	}
	m := found.(*mountSession)
	digest := sha256.Sum256([]byte(token))
	if m.setting.Name != name || !hmac.Equal(m.token[:], digest[:]) {
		rejectMountToken(w)
		return
	}
	if !m.acquire() {
		http.Error(w, "mount session unavailable", 410)
		return
	}
	defer m.release()
	op := r.PathValue("op")
	if op == "NextEvent" {
		// Client-reported counters are informational and never affect admission.
		m.stateMu.Lock()
		m.metrics.lastPoll = time.Now().UTC()
		if retries, err := strconv.ParseUint(r.Header.Get("X-Djfs-RPC-Retries"), 10, 64); err == nil {
			m.metrics.rpcRetries = &retries
		}
		m.stateMu.Unlock()
	}
	if op == "recover" || op == "sts" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		err := m.probe(ctx)
		cancel()
		if errors.Is(err, jfsclient.ErrMountWorkerGone) {
			http.Error(w, "mount session unavailable", http.StatusGone)
			return
		}
		if err != nil {
			w.Header().Set("X-Djfs-Unsent", "1")
			http.Error(w, "mount worker unavailable", http.StatusServiceUnavailable)
			return
		}
		if op == "recover" {
			respond(w, 200, map[string]string{"ID": id})
			return
		}
	}
	if strings.HasPrefix(op, "worker-") || op == "volume-format" || op == "workers" || op == "settings" || op == "snapshot" {
		http.NotFound(w, r)
		return
	}
	if op == "read-stream" {
		m.proxyReadStream(w, r)
		return
	}
	if op == "sts" {
		s.configGate.RLock()
		endpoint, err := s.createDefaults.EndpointFor(m.storage.Endpoint)
		s.configGate.RUnlock()
		if err != nil {
			http.Error(w, "volume storage endpoint unavailable", 409)
			return
		}
		bucket, err := m.storage.ShardBucket(r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		detach := context.AfterFunc(m.process, cancel)
		defer detach()
		sts := endpoint.STS
		if sts.Region == "" {
			sts.Region = m.storage.Region
		}
		cred, err := storageiam.MountCredentials(ctx, endpoint.Endpoint, endpoint.Account(), sts, bucket, m.setting.Name, m.access)
		s.observeSTS(m, bucket, cred.Expires)
		if err != nil {
			http.Error(w, "S3 STS could not issue volume credentials", 502)
			return
		}
		if m.process.Err() != nil {
			http.Error(w, "mount session unavailable", http.StatusGone)
			return
		}
		respond(w, 200, cred)
		return
	}
	if op == "Shutdown" {
		defer func() { s.mounts.sessions.Delete(id); m.close() }()
	}
	m.proxy.ServeHTTP(w, r)
}

type mountHello struct {
	Config    json.RawMessage
	Info      json.RawMessage
	ResumeKey string
}

// The worker enforces volume and client read-only settings together. Use that
// same effective mode for object credentials and for the FUSE handoff hash.
func mountOptions(raw json.RawMessage, volumeAccess string) (uint64, storageiam.Access, [32]byte, error) {
	var fields map[string]json.RawMessage
	var options struct {
		Sid      uint64
		ReadOnly bool
	}
	if json.Unmarshal(raw, &fields) != nil || fields == nil || json.Unmarshal(raw, &options) != nil {
		return 0, 0, [32]byte{}, errors.New("invalid mount configuration")
	}
	for key := range fields {
		if strings.EqualFold(key, "Sid") || strings.EqualFold(key, "ReadOnly") {
			delete(fields, key)
		}
	}
	access := storageiam.ReadWrite
	if options.ReadOnly || volumeAccess == filesystem.MountReadOnly {
		access = storageiam.ReadOnly
		fields["ReadOnly"] = json.RawMessage("true")
	}
	canonical, _ := json.Marshal(fields)
	return options.Sid, access, sha256.Sum256(canonical), nil
}

func (s *server) openMount(w http.ResponseWriter, r *http.Request, p filesystem.Profile, uuid, token string) {
	// Only the small opening request holds the deployment lock while reading
	// its body. A stalled upload must release this lock for configuration reload.
	deadline := time.Now().Add(20 * time.Second)
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	var hello mountHello
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&hello)
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil || len(hello.Config) == 0 {
		http.Error(w, "invalid mount configuration", 400)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	// A FUSE supervisor supplies a previous SID only after flushing that mount.
	// Reuse its native worker so its open files and locks survive.
	sid, access, configHash, err := mountOptions(hello.Config, p.MountAccess)
	if err != nil {
		http.Error(w, "invalid mount configuration", 400)
		return
	}
	if sid != 0 {
		if len(hello.ResumeKey) > 128 {
			http.Error(w, "invalid handoff key", 400)
			return
		}
		s.resumeMount(ctx, w, p, uuid, token, sid, configHash, hello.ResumeKey, hello.Info)
		return
	}
	f, err := s.runtime.Metadata.Setting(ctx, p)
	if err != nil && !errors.Is(err, jfsclient.ErrVolumeIdentity) {
		http.Error(w, "metadata server unavailable", http.StatusServiceUnavailable)
		return
	}
	if err != nil || f.UUID != uuid {
		http.Error(w, "volume identity unavailable", 409)
		return
	}
	binding, err := s.createDefaults.MountStorage(f.Storage, f.Bucket, f.Shards)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	id := rand.Text()
	if !s.mounts.track() {
		http.Error(w, "Console is shutting down", 503)
		return
	}
	record := mountRecord{Shared: true, Setting: f, Storage: binding, ConfigHash: configHash, Token: sha256.Sum256([]byte(token)), Access: access, ProfileHash: s.mountProfileHash(p), WorkerKey: rand.Text()}
	worker, err := s.runtime.StartMountWorker(ctx, s.ctx, record.WorkerKey, p, f, binding.ClientBucket, hello.Config, hello.Info)
	if err != nil {
		s.mounts.workers.Done()
		http.Error(w, "cannot open volume with paired JuiceFS worker", 502)
		return
	}
	m := s.newMountSession(id, worker, record)
	if err := s.saveMount(id, record); err != nil {
		worker.Stop()
		s.mounts.workers.Done()
		http.Error(w, "cannot persist mount session", 503)
		return
	}
	if !s.publishMount(id, m, p) {
		m.close()
		s.mounts.workers.Done()
		http.Error(w, "volume connection changed during mount", 409)
		return
	}
	s.watchMount(id, m, worker)
	respond(w, 200, map[string]any{"ID": id, "Format": worker.Format, "ReadOnly": m.access == storageiam.ReadOnly, "ReadStream": m.shared, "ReadStreams": maxReadStreams})
}

func (s *server) newMountSession(id string, worker *jfsclient.MountWorker, r mountRecord) *mountSession {
	m := &mountSession{
		metrics: sessionMetrics{ref: jfsclient.MetadataSessionRef(r.WorkerKey)},
		shared:  r.Shared, setting: r.Setting, storage: r.Storage, configHash: r.ConfigHash, token: r.Token,
		access: r.Access, process: worker.Context, probe: worker.Probe, lastUsed: time.Now(),
		stop: func() { s.mountFiles.remove(id); worker.Stop() },
	}
	m.handoff.Store(worker.Handoff)
	m.proxy = &httputil.ReverseProxy{Transport: worker.Transport, BufferPool: &mountBuffers, ModifyResponse: func(res *http.Response) error {
		if res.Request.URL.Path == "/FlushSession" && res.StatusCode == 200 {
			sid, _ := strconv.ParseUint(res.Header.Get("X-Djfs-Handoff"), 10, 64)
			m.handoff.Store(sid)
		}
		res.Header.Del("X-Djfs-Handoff")
		return nil
	}, Rewrite: func(pr *httputil.ProxyRequest) {
		pr.Out.URL = &url.URL{Scheme: "http", Host: "worker", Path: "/" + pr.In.PathValue("op")}
		pr.Out.Host = "worker"
		pr.Out.Header.Del("Authorization")
	}}
	return m
}

func (s *server) watchMount(id string, m *mountSession, worker *jfsclient.MountWorker) {
	go func() {
		defer s.mounts.workers.Done()
		defer s.mounts.sessions.CompareAndDelete(id, m)
		defer worker.Detach()
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-worker.Done:
				if s.ctx.Err() == nil {
					s.mountFiles.remove(id)
				}
				return
			case now := <-t.C:
				if s.ctx.Err() != nil || m.expire(now) {
					return
				}
			}
		}
	}()
}

// Invalidate live sessions when an administrator replaces their volume binding.
func (s *server) closeMountsIf(matches func(*mountSession) bool) {
	s.mounts.sessions.Range(func(id, value any) bool {
		m := value.(*mountSession)
		if matches(m) {
			s.mounts.sessions.Delete(id)
			m.close()
		}
		return true
	})
}

func (s *server) resumeMount(ctx context.Context, w http.ResponseWriter, p filesystem.Profile, uuid, token string, sid uint64, config [32]byte, key string, info json.RawMessage) {
	var found *mountSession
	var id string
	digest := sha256.Sum256([]byte(token))
	var pending bool
	// Check pending first. Recovery stores the live worker before removing its
	// pending entry, so a handoff never sees a gap during publication.
	s.mounts.pending.Range(func(_, v any) bool {
		r := v.(mountRecord)
		pending = r.Setting.Name == p.Name && r.Setting.UUID == uuid && r.ConfigHash == config && r.Token == digest
		return !pending
	})
	s.mounts.sessions.Range(func(sessionID, value any) bool {
		m := value.(*mountSession)
		if m.setting.Name == p.Name && m.setting.UUID == uuid && m.configHash == config && m.token == digest && m.handoff.Load() == sid {
			id = sessionID.(string)
			found = m
			return false
		}
		return true
	})
	if found == nil {
		if pending {
			mountReconnecting(w)
			return
		}
		http.Error(w, "previous mount session is unavailable or its configuration changed", 409)
		return
	}
	if !found.acquire() {
		http.Error(w, "mount session unavailable", 410)
		return
	}
	defer found.release()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, "http://worker/volume-format", bytes.NewReader(info))
	req.Header.Set("X-Djfs-Sid", strconv.FormatUint(sid, 10))
	req.Header.Set("X-Djfs-Resume-Key", key)
	res, err := found.proxy.Transport.RoundTrip(req)
	if err != nil {
		http.Error(w, "mount worker unavailable", 502)
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		http.Error(w, "previous mount session or volume configuration changed", 409)
		return
	}
	var format json.RawMessage
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&format) != nil {
		http.Error(w, "mount format unavailable", 502)
		return
	}
	respond(w, 200, map[string]any{"ID": id, "Resumed": true, "Format": format, "ReadOnly": found.access == storageiam.ReadOnly, "ReadStream": found.shared, "ReadStreams": maxReadStreams})
}
