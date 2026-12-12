package main

import (
	"context"
	"errors"
	"flag"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/juicedata/juicefs/pkg/meta"
)

// Console binds the listener inside its private directory and passes the
// exclusive file lock as well. Both survive Console re-exec and termination.
func runMetadataServer(args []string) error {
	flags := flag.NewFlagSet("djfs-meta-server", flag.ContinueOnError)
	limit := flags.Int("max-open-conns", 32, "maximum PostgreSQL connections per database pool")
	auto := flags.Bool("auto", false, "exit when all mounts have been idle for two minutes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *limit <= 0 {
		return errors.New("max-open-conns must be positive")
	}
	socket := os.NewFile(3, "metadata.sock")
	lock := os.NewFile(4, "metadata.lock")
	if socket == nil || lock == nil {
		return errors.New("missing metadata listener or lock")
	}
	defer lock.Close()
	listener, err := net.FileListener(socket)
	socket.Close()
	if err != nil {
		return err
	}
	defer listener.Close()
	if _, ok := listener.(*net.UnixListener); !ok {
		return errors.New("metadata server requires a private Unix socket")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	mounts := meta.NewMountServer(ctx, *limit)
	defer mounts.Close()
	if addr := os.Getenv("DJFS_READ_LISTEN"); addr != "" {
		if err := mounts.ListenReadTLS(addr, os.Getenv("DJFS_READ_TLS_CERT"), os.Getenv("DJFS_READ_TLS_KEY")); err != nil {
			return err
		}
	}
	var handler http.Handler = mounts
	if *auto {
		handler = idleServer(ctx, stop, mounts)
	}
	site := &http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	cancel := context.AfterFunc(ctx, func() { _ = site.Close() })
	defer cancel()
	err = site.Serve(listener)
	stop()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Keep a detached server alive through a Console restart. Serialize the idle
// decision with admission of new mounts, including in-flight /settings calls.
func idleServer(ctx context.Context, stop context.CancelFunc, mounts *meta.MountServer) http.Handler {
	var mu sync.Mutex
	last := time.Now()
	pending := 0
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				mu.Lock()
				if pending > 0 || !mounts.Idle() {
					last = now
				} else if now.Sub(last) >= 2*time.Minute {
					stop()
				}
				mu.Unlock()
			}
		}
	}()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/workers" || r.URL.Path == "/settings" {
			mu.Lock()
			if ctx.Err() != nil {
				mu.Unlock()
				http.Error(w, "metadata server stopping", 503)
				return
			}
			pending++
			mu.Unlock()
			defer func() {
				mu.Lock()
				pending--
				last = time.Now()
				mu.Unlock()
			}()
		}
		mounts.ServeHTTP(w, r)
	})
}
