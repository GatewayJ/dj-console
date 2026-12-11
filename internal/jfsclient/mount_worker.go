package jfsclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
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
	WorkerKey, MetaURL, UUID, Name, Storage, Bucket, ClientBucket string
	Shards                                                        int
	Config, Info                                                  json.RawMessage
	ReadOnly                                                      bool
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
	// RoundTrip only adds the private session header. Preserve the caller's
	// request while sharing the URL, body and cancellation context.
	out := req.WithContext(req.Context())
	out.Header = req.Header.Clone()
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

func mountDatabase(p filesystem.Profile) (workerInit, error) {
	addr, err := url.Parse(p.MetaURL)
	if err != nil || addr.Scheme != "postgres" {
		return workerInit{}, errors.New("invalid PostgreSQL worker configuration")
	}
	addr.User = url.UserPassword(addr.User.Username(), p.MetadataPassword())
	return workerInit{MetaURL: addr.String(), Name: p.Name}, nil
}

func (r *Runner) StartMountWorker(startup, lifetime context.Context, key string, p filesystem.Profile, f Setting, clientBucket string, config, info json.RawMessage) (*MountWorker, error) {
	if key == "" {
		return nil, errors.New("empty mount worker key")
	}
	init, err := mountDatabase(p)
	if err != nil {
		return nil, err
	}
	init.WorkerKey, init.UUID, init.Storage = key, f.UUID, f.Storage
	init.Bucket, init.ClientBucket, init.Shards = f.Bucket, clientBucket, f.Shards
	init.Config, init.Info, init.ReadOnly = config, info, p.MountAccess == filesystem.MountReadOnly
	if err := r.Metadata.request(startup, "workers", init, nil); err != nil {
		return nil, err
	}
	worker, err := r.ReconnectMountWorker(startup, lifetime, r.Metadata.Socket, key, f, clientBucket)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = StopMountWorker(cleanup, r.Metadata.Socket, key)
	}
	return worker, err
}

func (r *Runner) ReconnectMountWorker(startup, lifetime context.Context, socket, key string, f Setting, clientBucket string) (*MountWorker, error) {
	if key == "" {
		return nil, ErrMountWorkerGone
	}
	var t *workerTransport
	closeTransport := func() {}
	if r.Metadata != nil && socket == r.Metadata.Socket {
		t = &workerTransport{socket: r.Metadata.transport, key: key}
	} else {
		// An existing mount from the per-process server still has a private socket.
		t = newWorkerTransport(socket, key)
		closeTransport = t.socket.CloseIdleConnections
	}
	res, err := workerControl(startup, t, http.MethodGet)
	if err != nil {
		closeTransport()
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
		closeTransport()
		return nil, err
	}
	if state.Protocol != 1 || state.Bucket != f.Bucket || json.Unmarshal(state.Format, &format) != nil || format.Name != f.Name || format.UUID != f.UUID || !strings.EqualFold(format.Storage, f.Storage) || format.Bucket != clientBucket || format.Shards != f.Shards || format.AccessKey != "" || format.SecretKey != "" || format.SessionToken != "" {
		closeTransport()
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
		defer closeTransport()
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
