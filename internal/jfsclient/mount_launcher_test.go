package jfsclient

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestMetadataServerOwnsPrivateListener(t *testing.T) {
	dir, err := os.MkdirTemp("", "djfs-listener-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	cli := filepath.Join(dir, "cli")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexec sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd, err := startMetadataServer(dir, cli, 4, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	info, err := os.Stat(filepath.Join(dir, "metadata.sock"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("insecure metadata socket", err)
	}
	if other, err := startMetadataServer(dir, cli, 4, true); !errors.Is(err, syscall.EWOULDBLOCK) {
		if other != nil {
			_ = other.Process.Kill()
			_ = other.Wait()
		}
		t.Fatalf("second server acquired a live socket: %v", err)
	}
}

func TestExternalMetadataServerDoesNotLaunchLocalProcesses(t *testing.T) {
	dir := t.TempDir()
	client := NewMetadataClient(dir, "/missing/juicefs", 8, true)
	defer client.Close()
	req, _ := http.NewRequestWithContext(t.Context(), "GET", "http://metadata/worker-state", nil)
	if _, err := client.transport.RoundTrip(req); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected a missing external socket", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "metadata.lock")); !os.IsNotExist(err) {
		t.Fatal("unexpected local metadata server", err)
	}
}
