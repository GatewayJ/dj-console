package jfsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"

	"juicefs-console/internal/filesystem"
)

var ErrVolumeIdentity = errors.New("invalid metadata volume identity")

var mountID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func ValidMountID(id string) bool { return mountID.MatchString(id) }

func ResolveCLI(requested string) (string, error) {
	if requested == "" {
		requested = os.Getenv("DJFS_CLI")
	}
	if requested == "" {
		requested = os.Getenv("JUICEFS_CLI")
	}
	if requested == "" {
		requested = "djfs"
		if self, err := os.Executable(); err == nil {
			sibling := filepath.Join(filepath.Dir(self), requested)
			if _, err := exec.LookPath(sibling); err == nil {
				requested = sibling
			}
		}
	}
	bin, err := exec.LookPath(requested)
	if err != nil {
		return "", fmt.Errorf("请安装 djfs 或使用 -djfs 指定路径: %w", err)
	}
	return filepath.Abs(bin)
}

const DefaultPoolLimit = 32

type MetadataClient struct {
	Socket    string
	transport *http.Transport
}

// With automatic startup, only a failed local dial can start a server. Never
// resubmit a request whose body may already have reached an existing session.
func NewMetadataClient(dir, cli string, limit int, external bool) *MetadataClient {
	m := &MetadataClient{Socket: filepath.Join(dir, "metadata.sock")}
	var startup sync.Mutex
	dial := func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", m.Socket)
	}
	m.transport = &http.Transport{
		IdleConnTimeout:     60 * time.Second,
		MaxIdleConnsPerHost: 128,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := dial(ctx)
			if err == nil || external || (!errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED)) {
				return conn, err
			}
			startup.Lock()
			defer startup.Unlock()
			if conn, err = dial(ctx); err == nil || ctx.Err() != nil {
				return conn, err
			}
			cmd, err := startMetadataServer(dir, cli, limit, true)
			if err != nil {
				return nil, err
			}
			go func() { _ = cmd.Wait() }()
			return dial(ctx)
		},
	}
	return m
}

func (m *MetadataClient) Close() { m.transport.CloseIdleConnections() }

func (m *MetadataClient) request(ctx context.Context, endpoint string, init workerInit, result *Setting) error {
	body, err := json.Marshal(init)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://metadata/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := m.transport.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("metadata server unavailable: %w", err)
	}
	defer res.Body.Close()
	if result == nil && res.StatusCode == http.StatusCreated {
		return nil
	}
	if result != nil && res.StatusCode == http.StatusOK {
		return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(result)
	}
	if res.StatusCode == http.StatusConflict && result != nil {
		return ErrVolumeIdentity
	}
	return fmt.Errorf("metadata server returned HTTP %d", res.StatusCode)
}

func (m *MetadataClient) Setting(ctx context.Context, p filesystem.Profile) (Setting, error) {
	var f Setting
	init, err := mountDatabase(p)
	if err != nil {
		return f, err
	}
	if err := m.request(ctx, "settings", init, &f); err != nil {
		return f, err
	}
	if f.Name != p.Name || f.UUID == "" {
		return f, ErrVolumeIdentity
	}
	return f, nil
}

// The child inherits the socket and the lock on fd 3 and 4. Its argv and
// environment are independent of the volumes served over the private socket.
func startMetadataServer(dir, cli string, limit int, auto bool) (*exec.Cmd, error) {
	if limit <= 0 {
		return nil, errors.New("max-open-conns must be positive")
	}
	lock, err := os.OpenFile(filepath.Join(dir, "metadata.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("cannot lock metadata server directory: %w", err)
	}
	socket := filepath.Join(dir, "metadata.sock")
	if fi, err := os.Lstat(socket); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("metadata socket path is occupied")
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		return nil, err
	}
	file, err := listener.File()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	cmd := exec.Command(cli, "djfs-meta-server", "-max-open-conns", strconv.Itoa(limit))
	cmd.ExtraFiles = []*os.File{file, lock}
	cmd.Env = childEnv(filesystem.Profile{})
	for _, key := range []string{"DJFS_READ_LISTEN", "DJFS_READ_TLS_CERT", "DJFS_READ_TLS_KEY"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	if auto {
		cmd.Args = append(cmd.Args, "-auto")
		detachMountProcess(cmd)
	} else {
		cmd.Stderr = os.Stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	return cmd, nil
}

func ServeMetadataServer(ctx context.Context, dir, cli string, limit int) error {
	cmd, err := startMetadataServer(dir, cli, limit, false)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Signal(syscall.SIGTERM) })
	defer stop()
	return cmd.Wait()
}
