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
	"strings"
	"syscall"
	"time"
)

var mountID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func ValidMountID(id string) bool { return mountID.MatchString(id) }

func ResolveCLI(requested string) (string, error) {
	if requested == "" {
		requested = "juicefs"
		if self, err := os.Executable(); err == nil {
			sibling := filepath.Join(filepath.Dir(self), requested)
			if _, err := exec.LookPath(sibling); err == nil {
				requested = sibling
			}
		}
	}
	bin, err := exec.LookPath(requested)
	if err != nil {
		return "", fmt.Errorf("请安装 JuiceFS CLI 或使用 -juicefs 指定路径: %w", err)
	}
	return filepath.Abs(bin)
}

func NewSocketMountWorkerLauncher(dir string) func(context.Context, []byte) error {
	socket := filepath.Join(dir, "launcher.sock")
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	return func(ctx context.Context, bootstrap []byte) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://launcher/workers", bytes.NewReader(bootstrap))
		if err != nil {
			return err
		}
		res, err := transport.RoundTrip(req)
		if err != nil {
			return fmt.Errorf("mount worker launcher unavailable: %w", err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusCreated {
			return fmt.Errorf("mount worker launcher returned HTTP %d", res.StatusCode)
		}
		return nil
	}
}

func launcherHandler(dir string, launch func(context.Context, []byte) error) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /workers", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
		var init workerInit
		if err != nil || json.Unmarshal(body, &init) != nil || init.WorkerKey == "" {
			http.Error(w, "invalid worker bootstrap", http.StatusBadRequest)
			return
		}
		base := filepath.Base(init.Socket)
		id, ok := strings.CutPrefix(base, "m-")
		if !ok || !ValidMountID(id) || init.Socket != filepath.Join(dir, base) {
			http.Error(w, "invalid worker socket", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := launch(ctx, body); err != nil {
			http.Error(w, "could not start worker", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})
	return mux
}

// The listener and its children run in a separate service or container so that
// replacing the Console container preserves the native PostgreSQL sessions.
func ServeMountWorkerLauncher(ctx context.Context, dir, cli string) error {
	lock, err := os.OpenFile(filepath.Join(dir, "launcher.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("cannot lock mount worker launcher directory: %w", err)
	}
	socket := filepath.Join(dir, "launcher.sock")
	if fi, err := os.Lstat(socket); err == nil && fi.Mode()&os.ModeSocket == 0 {
		return errors.New("launcher socket path is occupied")
	} else if err == nil {
		if err := os.Remove(socket); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		return err
	}
	server := &http.Server{
		Handler: launcherHandler(dir, func(ctx context.Context, body []byte) error {
			return LaunchMountWorker(ctx, cli, body)
		}),
		ReadTimeout: 10 * time.Second,
		IdleTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	err = server.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
