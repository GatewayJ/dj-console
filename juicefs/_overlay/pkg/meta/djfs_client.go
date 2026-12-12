package meta

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

type rpcMeta struct {
	rpcRetries          atomic.Uint64
	reads               *mountReadStream
	resumed             bool
	initialChroot       sync.Once // The native root survives a supervisor handoff.
	conf                *Config
	endpoint, token, id string
	client              *http.Client
	ctx                 context.Context
	cancel              context.CancelFunc
	terminate           context.CancelCauseFunc
	startMu             sync.Mutex
	started             bool
	recorded            bool
	closing             atomic.Bool
	shutdown            sync.Once
	shutdownErr         error
	mu                  sync.Mutex
	reconnecting        *reconnectAttempt
	format              *Format
	callbacks           map[uint32]MsgCallback
	reload              []func(*Format)
}

func init() { Register("djfs", newRPCMeta) }

func newRPCMeta(_ string, addr string, conf *Config) (Meta, error) {
	u, err := url.Parse("https://" + addr)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Count(u.Path, "/") != 1 || len(u.Path) < 2 {
		return nil, errors.New("expected djfs://console/volume")
	}
	path := conf.DJTokenFile
	if path == "" {
		path = os.Getenv("DJFS_TOKEN_FILE")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read mount token: %w", err)
	}
	ctx, terminate := context.WithCancelCause(context.Background())
	cancel := func() { terminate(context.Canceled) }
	m := &rpcMeta{
		conf: conf, endpoint: "https://" + u.Host + "/mount/v1" + u.EscapedPath() + "/",
		token: strings.TrimSpace(string(data)), ctx: ctx, cancel: cancel, terminate: terminate,
		callbacks: make(map[uint32]MsgCallback),
		client:    &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	reply, err := m.openHandshake(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	if reply.ReadStream {
		m.reads = newMountReadStream(reply.ReadStreams)
		context.AfterFunc(ctx, m.reads.close)
	}
	m.resumed = reply.Resumed
	conf.ReadOnly = conf.ReadOnly || reply.ReadOnly
	m.id = reply.ID + "/"
	m.format = &reply.Format
	return m, nil
}

// Only session lifecycle calls with an idempotent server response use this retry.
func retrySessionReply(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	var transport *url.Error
	return errors.As(err, &transport) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

type mountHandshake struct {
	ReadStream        bool
	ReadStreams       int
	ID                string
	ReadOnly, Resumed bool
	Format            Format
}

func (m *rpcMeta) openHandshake(parent context.Context) (mountHandshake, error) {
	// A supervisor handoff is idempotent for this exact resume key. A new
	// mount has no previous SID and allocates a worker on its first request.
	resume := m.conf.Sid != 0
	var key string
	timeout := 30 * time.Second
	if resume {
		key = rand.Text()
		timeout = mountWorkerIdle
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	info := &baseMeta{conf: m.conf}
	hello, err := json.Marshal(struct {
		Config    *Config
		Info      json.RawMessage
		ResumeKey string `json:",omitempty"`
	}{m.conf, json.RawMessage(info.newSessionInfo()), key})
	if err != nil {
		return mountHandshake{}, err
	}
	if !resume {
		return m.readHandshake(ctx, hello)
	}
	for delay := reconnectMinDelay; ; delay = min(reconnectMaxDelay, delay*2) {
		// The server gives each open request twenty seconds. A stalled
		// transport must leave time to reattach during the worker lease.
		attempt, stop := context.WithTimeout(ctx, 25*time.Second)
		reply, err := m.readHandshake(attempt, hello)
		stop()
		if err == nil {
			if !reply.Resumed {
				return mountHandshake{}, errors.New("Console did not resume the original mount session")
			}
			return reply, nil
		}
		if !transientMountError(err) && !errors.Is(err, context.DeadlineExceeded) {
			return mountHandshake{}, err
		}
		select {
		case <-ctx.Done():
			return mountHandshake{}, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (m *rpcMeta) readHandshake(ctx context.Context, body []byte) (mountHandshake, error) {
	var reply mountHandshake
	res, err := m.post(ctx, "open", body)
	if err != nil {
		return reply, err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&reply); err != nil {
		return reply, err
	}
	if reply.ID == "" || reply.Format.UUID == "" {
		return reply, errors.New("invalid mount handshake")
	}
	return reply, nil
}

func (m *rpcMeta) postOnce(ctx context.Context, path string, data []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", m.endpoint+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	// Report cumulative client retries on the existing lease poll. Never
	// add a metrics request or change which operations may be replayed.
	if path == m.id+"NextEvent" {
		req.Header.Set("X-Djfs-RPC-Retries", strconv.FormatUint(m.rpcRetries.Load(), 10))
	}
	res, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		failure := rpcHTTPError{
			operation: path[strings.LastIndexByte(path, '/')+1:],
			status:    res.StatusCode,
			unsent:    res.StatusCode == http.StatusServiceUnavailable && res.Header.Get("X-Djfs-Unsent") == "1",
		}
		if m.id != "" && m.terminate != nil && terminalMountError(failure) {
			m.terminate(failure)
		}
		return nil, failure
	}
	return res, nil
}

type rpcHTTPError struct {
	operation string
	status    int
	unsent    bool
}

func (e rpcHTTPError) Error() string {
	return fmt.Sprintf("mount RPC %s returned HTTP %d", e.operation, e.status)
}
func terminalMountError(err error) bool {
	var response rpcHTTPError
	return errors.As(err, &response) && (response.status == http.StatusGone || response.status == http.StatusUnauthorized)
}

type caller struct {
	UID, PID     uint32
	PrimaryGroup *uint32 `msgpack:",omitempty"`
	GIDs         []uint32
	Check        bool
	Behavior, OS string
}

const maxMountRequestSize = 64 << 20

type rpcBody struct{ bytes.Buffer }

func (b *rpcBody) Write(p []byte) (int, error) {
	if len(p) > maxMountRequestSize-b.Len() {
		return 0, syscall.E2BIG
	}
	return b.Buffer.Write(p)
}

func (b *rpcBody) WriteByte(v byte) error {
	if b.Len() >= maxMountRequestSize {
		return syscall.E2BIG
	}
	return b.Buffer.WriteByte(v)
}

func (m *rpcMeta) request(ctx, identity context.Context, op string, arg any) (*http.Response, error) {
	var who caller
	if c, ok := identity.(Context); ok {
		who = caller{OS: runtime.GOOS, UID: c.Uid(), PID: c.Pid(), GIDs: c.Gids(), Check: c.CheckPermission()}
		// FUSE reports the effective GID in the request header, while its
		// supplementary group list is cached by process ID.
		if gid := c.Gid(); len(who.GIDs) == 0 || gid != who.GIDs[0] {
			who.PrimaryGroup = &gid
		}
		who.Behavior, _ = c.Value(CtxKey("behavior")).(string)
	}
	return m.postPayload(ctx, m.id+op, mountPayload{who: &who, arg: arg})
}
func (m *rpcMeta) call(ctx context.Context, op string, arg, out any) error {
	var lostReply bool
	decode := func(r io.Reader) error {
		err := decodeMountReply(r, out)
		lostReply = transientMountError(err)
		return err
	}
	err := m.readReply(ctx, op, arg, decode)
	if err != nil && lostReply && m.id != "" && m.ctx != nil {
		m.reconnect(true)
		if replayableMountCall(op) {
			// A truncated MessagePack response may have populated some fields.
			reflect.ValueOf(out).Elem().SetZero()
			m.rpcRetries.Add(1)
			return m.readReply(ctx, op, arg, decode)
		}
	}
	return err
}
func (m *rpcMeta) readReply(ctx context.Context, op string, arg any, read func(io.Reader) error) (err error) {
	// The server can finish closing a session before the Shutdown reply arrives.
	// A concurrent event poll may then report 410. Still wait for the actual
	// result of Shutdown, bounded by its own deadline.
	followSession := m.ctx != nil && op != "Shutdown"
	if followSession {
		if cause := context.Cause(m.ctx); cause != nil {
			return cause
		}
		defer func() {
			if cause := context.Cause(m.ctx); err != nil && terminalMountError(cause) {
				err = cause
			}
		}()
	}
	identity := ctx
	// FUSE reports interrupts on a channel separate from context.Context.
	var interrupt <-chan struct{}
	if c, ok := ctx.(interface {
		RPCInterrupt() (context.Context, <-chan struct{})
	}); ok {
		ctx, interrupt = c.RPCInterrupt()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if interrupt != nil {
		// One waiter handles both FUSE interrupts and mount shutdown. Avoid
		// adding and removing a callback on the shared session per lookup.
		var done <-chan struct{}
		if followSession {
			done = m.ctx.Done()
		}
		go func() {
			select {
			case <-interrupt:
			case <-done:
			case <-ctx.Done():
				return
			}
			cancel()
		}()
	} else if followSession {
		stop := context.AfterFunc(m.ctx, cancel)
		defer stop()
	}
	res, err := m.request(ctx, identity, op, arg)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return read(res.Body)
}
func callErrno(ctx context.Context, err error) syscall.Errno {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return syscall.ETIMEDOUT
	}
	if c, ok := ctx.(Context); ok && c.Canceled() {
		return syscall.EINTR
	}
	if errors.Is(err, syscall.E2BIG) {
		return syscall.E2BIG
	}
	var response rpcHTTPError
	if errors.As(err, &response) {
		switch response.status {
		case http.StatusRequestEntityTooLarge:
			return syscall.E2BIG
		case http.StatusGone:
			return syscall.ESTALE
		case http.StatusUnauthorized:
			return syscall.EACCES
		}
	}
	if errors.Is(err, context.Canceled) {
		return syscall.EINTR
	}
	return syscall.EIO
}

type RPCStatus struct {
	Code   string
	Failed bool
}

var errnoNames = map[string]syscall.Errno{
	"EPIPE":        syscall.EPIPE,
	"ETIMEDOUT":    syscall.ETIMEDOUT,
	"E2BIG":        syscall.E2BIG,
	"EOVERFLOW":    syscall.EOVERFLOW,
	"EPERM":        syscall.EPERM,
	"ENOENT":       syscall.ENOENT,
	"EINTR":        syscall.EINTR,
	"EIO":          syscall.EIO,
	"ENXIO":        syscall.ENXIO,
	"EBADF":        syscall.EBADF,
	"EAGAIN":       syscall.EAGAIN,
	"ENOMEM":       syscall.ENOMEM,
	"EACCES":       syscall.EACCES,
	"EFAULT":       syscall.EFAULT,
	"EBUSY":        syscall.EBUSY,
	"EEXIST":       syscall.EEXIST,
	"EXDEV":        syscall.EXDEV,
	"ENODEV":       syscall.ENODEV,
	"ENOTDIR":      syscall.ENOTDIR,
	"EISDIR":       syscall.EISDIR,
	"EINVAL":       syscall.EINVAL,
	"ENFILE":       syscall.ENFILE,
	"EMFILE":       syscall.EMFILE,
	"EFBIG":        syscall.EFBIG,
	"ENOSPC":       syscall.ENOSPC,
	"EROFS":        syscall.EROFS,
	"EMLINK":       syscall.EMLINK,
	"ERANGE":       syscall.ERANGE,
	"EDEADLK":      syscall.EDEADLK,
	"ENAMETOOLONG": syscall.ENAMETOOLONG,
	"ENOLCK":       syscall.ENOLCK,
	"ENOSYS":       syscall.ENOSYS,
	"ENOTEMPTY":    syscall.ENOTEMPTY,
	"ELOOP":        syscall.ELOOP,
	"ENOTSUP":      syscall.ENOTSUP,
	"EDQUOT":       syscall.EDQUOT,
	"ESTALE":       syscall.ESTALE,
	"ENOATTR":      ENOATTR,
	"ENODATA":      ENOATTR,
}

func (s *RPCStatus) set(e syscall.Errno) {
	if e == 0 {
		return
	}
	s.Code = "EIO"
	for name, v := range errnoNames {
		if v == e {
			s.Code = name
			return
		}
	}
}
func (s RPCStatus) errno() syscall.Errno {
	if s.Code == "" {
		return 0
	}
	if e, ok := errnoNames[s.Code]; ok {
		return e
	}
	return syscall.EIO
}
func (m *rpcMeta) Name() string      { return "djfs" }
func (m *rpcMeta) GetFormat() Format { m.mu.Lock(); defer m.mu.Unlock(); return *m.format.Clone() }
func (m *rpcMeta) Load(check bool) (*Format, error) {
	f := m.GetFormat()
	if check {
		return &f, f.CheckVersion()
	}
	return &f, nil
}
func (m *rpcMeta) OnMsg(t uint32, cb MsgCallback) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.callbacks[t] = cb
}
func (m *rpcMeta) OnReload(f func(*Format)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reload = append(m.reload, f)
}
func (m *rpcMeta) NewSession(record bool) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	if m.started {
		if record != m.recorded {
			return errors.New("mount session already started with different recording settings")
		}
		return nil
	}
	if !m.resumed {
		var sid uint64
		err := m.call(m.ctx, "NewSession", record, &sid)
		if retrySessionReply(m.ctx, err) {
			err = m.call(m.ctx, "NewSession", record, &sid)
		}
		if err != nil {
			return err
		}
		m.conf.Sid = sid
	}
	m.started, m.recorded = true, record
	go m.events()
	return nil
}
func (m *rpcMeta) FlushSession() {
	var ok bool
	err := m.call(m.ctx, "FlushSession", true, &ok)
	if retrySessionReply(m.ctx, err) {
		err = m.call(m.ctx, "FlushSession", true, &ok)
	}
	if err != nil {
		logger.Errorf("flush mount session: %s", err)
	}
}
func (m *rpcMeta) CloseSession() error { return m.Shutdown() }
func (m *rpcMeta) Shutdown() error {
	m.shutdown.Do(func() {
		m.closing.Store(true)
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		var ok bool
		m.shutdownErr = m.call(ctx, "Shutdown", true, &ok)
		m.cancel()
		m.client.CloseIdleConnections()
	})
	return m.shutdownErr
}
func (m *rpcMeta) DumpMeta(w io.Writer, root Ino, threads int, keepSecret, fast, skipTrash bool) error {
	if keepSecret {
		return syscall.ENOTSUP
	}
	res, err := m.request(m.ctx, m.ctx, "DumpMeta", dumpArgs{root, threads, fast, skipTrash})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = io.Copy(w, res.Body)
	if err == nil && res.Trailer.Get("X-Djfs-Dump") != "ok" {
		return errors.New("incomplete metadata dump")
	}
	return err
}
func (m *rpcMeta) S3CredentialsForShard(shard int) aws.CredentialsProvider {
	source := aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) { return m.retrieveSTS(ctx, shard) })
	return aws.NewCredentialsCache(source, func(o *aws.CredentialsCacheOptions) {
		o.ExpiryWindow = time.Minute
		o.ExpiryWindowJitterFrac = 0.25
	})
}
func (m *rpcMeta) retrieveSTS(ctx context.Context, shard int) (aws.Credentials, error) {
	// The cache runs one refresh per shard and lets individual S3 callers
	// cancel their own waits. Keep the shared refresh alive across a Console
	// restart, bounded by the mount lifetime and worker recovery period.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if m.ctx != nil {
		stop := context.AfterFunc(m.ctx, cancel)
		defer stop()
	}
	var c aws.Credentials
	for attempt := 0; ; attempt++ {
		res, err := m.post(ctx, m.id+"sts?shard="+strconv.Itoa(shard), nil)
		if err != nil {
			return aws.Credentials{}, err
		}
		c = aws.Credentials{}
		err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&c)
		res.Body.Close()
		if err == nil {
			break
		}
		if attempt != 0 || ctx.Err() != nil || m.id == "" || m.ctx == nil || !transientMountError(err) {
			return aws.Credentials{}, err
		}
		m.reconnect(true)
	}
	if c.AccessKeyID == "" || c.SecretAccessKey == "" || c.SessionToken == "" || !c.Expires.After(time.Now()) {
		return aws.Credentials{}, errors.New("invalid mount STS response")
	}
	c.CanExpire = true
	c.Source = "dj-console"
	return c, nil
}

// A nil slice passed by address is a valid output parameter to Read, GetXattr
// and Readdir. MessagePack nil alone cannot distinguish it from a nil pointer.
type rpcPointer[T any] struct {
	Present bool
	Value   T
}

func packPointer[T any](p *T) rpcPointer[T] {
	if p == nil {
		return rpcPointer[T]{}
	}
	return rpcPointer[T]{true, *p}
}
func (p *rpcPointer[T]) pointer() *T {
	if !p.Present {
		return nil
	}
	return &p.Value
}
func (p rpcPointer[T]) copyTo(out *T) {
	if out != nil && p.Present {
		*out = p.Value
	}
}
