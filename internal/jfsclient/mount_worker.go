package jfsclient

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
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"juicefs-console/internal/filesystem"
)

var ErrMountWorkerGone = errors.New("mount worker is unavailable")

// Done closes when this Console releases its attachment or the worker exits.
// Detach preserves the native session. Stop asks the worker to close it.
type MountWorker struct {
	Format    json.RawMessage
	Transport http.RoundTripper
	Context   context.Context
	Stop      context.CancelFunc
	Detach    context.CancelFunc
	Done      <-chan struct{}
	Handoff   uint64
}

type workerInit struct {
	Socket, WorkerKey, MetaURL, UUID, Name, Storage, Bucket, ClientBucket string
	Shards                                                                int
	Config, Info                                                          json.RawMessage
	ReadOnly                                                              bool
}

type workerTransport struct {
	socket *http.Transport
	key    string
}

func newWorkerTransport(socket, key string) *workerTransport {
	return &workerTransport{key: key, socket: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
}

func (t *workerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header.Set("X-Djfs-Worker-Key", t.key)
	return t.socket.RoundTrip(out)
}

func workerControl(ctx context.Context, transport http.RoundTripper, method string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://worker/worker-state", nil)
	if err != nil {
		return nil, err
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		if (errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)) && ctx.Err() == nil {
			return nil, ErrMountWorkerGone
		}
		return nil, err
	}
	if res.StatusCode == http.StatusGone || res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusNotFound {
		res.Body.Close()
		return nil, ErrMountWorkerGone
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNoContent {
		res.Body.Close()
		return nil, errors.New("mount worker temporarily unavailable")
	}
	return res, nil
}

func workerCommand(ctx context.Context, transport http.RoundTripper, method string) error {
	res, err := workerControl(ctx, transport, method)
	if err == nil {
		res.Body.Close()
	}
	return err
}

// Probe renews the lease for a client that has authenticated to this Console.
func (w *MountWorker) Probe(ctx context.Context) error {
	return workerCommand(ctx, w.Transport, http.MethodPatch)
}

func StopMountWorker(ctx context.Context, socket, key string) error {
	t := newWorkerTransport(socket, key)
	defer t.socket.CloseIdleConnections()
	return workerCommand(ctx, t, http.MethodDelete)
}

func (r *Runner) StartMountWorker(startup, lifetime context.Context, socket, key string, p filesystem.Profile, f Setting, clientBucket string, config, info json.RawMessage) (*MountWorker, error) {
	addr, err := url.Parse(p.MetaURL)
	if err != nil || addr.Scheme != "postgres" || key == "" {
		return nil, errors.New("invalid PostgreSQL worker configuration")
	}
	addr.User = url.UserPassword(addr.User.Username(), p.MetadataPassword())
	init := workerInit{Socket: socket, WorkerKey: key, MetaURL: addr.String(), UUID: f.UUID, Name: p.Name, Storage: f.Storage, Bucket: f.Bucket, ClientBucket: clientBucket, Shards: f.Shards, Config: config, Info: info, ReadOnly: p.MountAccess == filesystem.MountReadOnly}
	data, err := json.Marshal(init)
	if err != nil {
		return nil, err
	}
	if r.MountWorkerLauncher != nil {
		err = r.MountWorkerLauncher(startup, data)
	} else {
		err = LaunchMountWorker(startup, r.CLI, data)
	}
	if err != nil {
		return nil, err
	}
	worker, err := r.ReconnectMountWorker(startup, lifetime, socket, key, f, clientBucket)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = StopMountWorker(cleanup, socket, key)
	}
	return worker, err
}

// LaunchMountWorker waits for the native PostgreSQL driver and the private
// listener. After readiness the worker owns its lifetime, including its lease.
func LaunchMountWorker(ctx context.Context, cli string, bootstrap []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.Command(cli, "djfs-meta-worker")
	detachMountProcess(cmd)
	cmd.Env = childEnv(filesystem.Profile{})
	cmd.Stdin = bytes.NewReader(bootstrap)
	output, childOutput, err := os.Pipe()
	if err != nil {
		return err
	}
	defer output.Close()
	cmd.Stdout = childOutput
	err = cmd.Start()
	_ = childOutput.Close()
	if err != nil {
		return errors.New("cannot start paired JuiceFS worker")
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	ready := make(chan bool, 1)
	go func() {
		var reply struct{ Protocol int }
		ready <- json.NewDecoder(io.LimitReader(output, 4096)).Decode(&reply) == nil && reply.Protocol == 1
	}()
	select {
	case ok := <-ready:
		if ok {
			return nil
		}
	case <-ctx.Done():
	}
	_ = cmd.Process.Kill()
	<-done
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("cannot start paired JuiceFS worker")
}

func (r *Runner) ReconnectMountWorker(startup, lifetime context.Context, socket, key string, f Setting, clientBucket string) (*MountWorker, error) {
	if key == "" {
		return nil, ErrMountWorkerGone
	}
	t := newWorkerTransport(socket, key)
	res, err := workerControl(startup, t, http.MethodGet)
	if err != nil {
		t.socket.CloseIdleConnections()
		return nil, err
	}
	defer res.Body.Close()
	var state struct {
		Protocol int
		Bucket   string
		Format   json.RawMessage
		Handoff  uint64
	}
	var format struct {
		Name, UUID, Storage, Bucket, AccessKey, SecretKey, SessionToken string
		Shards                                                          int
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&state); err != nil {
		t.socket.CloseIdleConnections()
		return nil, err
	}
	if state.Protocol != 1 || state.Bucket != f.Bucket || json.Unmarshal(state.Format, &format) != nil || format.Name != f.Name || format.UUID != f.UUID || !strings.EqualFold(format.Storage, f.Storage) || format.Bucket != clientBucket || format.Shards != f.Shards || format.AccessKey != "" || format.SecretKey != "" || format.SessionToken != "" {
		t.socket.CloseIdleConnections()
		return nil, ErrMountWorkerGone
	}
	attachment, detach := context.WithCancel(lifetime)
	w := &MountWorker{Format: state.Format, Handoff: state.Handoff, Transport: t, Context: attachment, Detach: detach, Done: attachment.Done()}
	w.Stop = sync.OnceFunc(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = workerCommand(ctx, t, http.MethodDelete)
			detach()
		}()
	})
	go func() {
		defer t.socket.CloseIdleConnections()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-attachment.Done():
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(attachment, 3*time.Second)
				err := workerCommand(ctx, t, http.MethodHead)
				cancel()
				if errors.Is(err, ErrMountWorkerGone) {
					detach()
					return
				}
			}
		}
	}()
	return w, nil
}
