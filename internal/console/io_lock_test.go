package console

import (
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

// Enter the normal upload route, hold the request body open and change the
// registered volume. The old upload must not reach the replacement.
func TestUploadAllowsConfigurationWriter(t *testing.T) {
	p := filesystem.Profile{Name: "demo", MetaURL: "postgres://old/db"}
	s := server{profiles: map[string]filesystem.Profile{p.Name: p}, dir: t.TempDir(), transfers: make(chan struct{}, 1),
		sessions: map[[32]byte]time.Time{sha256.Sum256([]byte("session")): time.Now().Add(time.Hour)}}
	reader, writer := io.Pipe()
	defer writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/volumes/demo/files?path=/file", reader)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-JuiceFS-Upload", "1")
	req.AddCookie(&http.Cookie{Name: "jfs_session", Value: "session"})
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); s.routes().ServeHTTP(response, req) }()
	if _, err := writer.Write([]byte("file")); err != nil {
		t.Fatal(err)
	}
	if !s.configGate.TryLock() {
		t.Fatal("upload retained configuration lock")
	}
	s.mu.Lock()
	p.MetaURL = "postgres://replacement/db"
	s.profiles[p.Name] = p
	s.mu.Unlock()
	s.configGate.Unlock()
	writer.Close()
	<-done
	if response.Code != http.StatusConflict {
		t.Fatalf("stale upload returned %d", response.Code)
	}
}

func TestMonitoringAllowsConfigurationWriter(t *testing.T) {
	dir := t.TempDir()
	worker := filepath.Join(dir, "worker")
	if err := os.WriteFile(worker, []byte("#!/bin/sh\ntouch \"$0.started\"\nwhile [ ! -e \"$0.finish\" ]; do sleep .02; done\nprintf '{}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := filesystem.Profile{Name: "demo", MetaURL: "postgres://old/db"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := server{ctx: ctx, profiles: map[string]filesystem.Profile{p.Name: p}, runtime: jfsclient.NewRunner("", worker, dir)}
	done := make(chan struct{})
	go func() { defer close(done); s.pollVolumes() }()
	for {
		if _, err := os.Stat(worker + ".started"); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("monitor did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !s.configGate.TryLock() {
		t.Fatal("monitor retained configuration lock")
	}
	s.mu.Lock()
	p.MetaURL = "postgres://replacement/db"
	s.profiles[p.Name] = p
	s.mu.Unlock()
	s.configGate.Unlock()
	if err := os.WriteFile(worker+".finish", nil, 0600); err != nil {
		t.Fatal(err)
	}
	<-done
	if len(s.samples) != 0 {
		t.Fatal("previous volume sample retained after rebind")
	}
}
