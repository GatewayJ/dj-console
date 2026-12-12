package console

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/postgres/statestore"
)

func TestDownloadableClientBuild(t *testing.T) {
	for _, tc := range []struct{ path, platform, filename string }{
		{"github.com/juicedata/juicefs/cmd/djfs", "linux", "djfs"},
		{"github.com/juicedata/juicefs/cmd/djfs", "windows", "djfs.exe"},
		{"github.com/juicedata/juicefs", "linux", ""},
	} {
		build := debug.BuildInfo{Path: tc.path, Settings: []debug.BuildSetting{
			{Key: "GOOS", Value: tc.platform}, {Key: "GOARCH", Value: "amd64"},
		}}
		artifact, ok := identifyClientBinary(&build, 1024)
		if ok != (tc.filename != "") || artifact.Filename != tc.filename {
			t.Errorf("download %s on %s: filename=%q accepted=%t", tc.path, tc.platform, artifact.Filename, ok)
		}
	}
}

func TestMonitoringAdminAccess(t *testing.T) {
	key := sha256.Sum256([]byte("admin"))
	s := server{sessions: map[[32]byte]time.Time{key: time.Now().Add(time.Hour)}, runtime: &jfsclient.Runner{}}
	h := s.routes()
	call := func(method, path string, admin bool, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		if admin {
			r.AddCookie(&http.Cookie{Name: "jfs_session", Value: "admin"})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: status %d, headers %v", path, w.Code, w.Header())
		}
		return w.Body.String()
	}
	for _, path := range []string{"/api/client-binary", "/api/client-binary/info", "/api/monitoring", "/api/monitoring?volume=alpha"} {
		call("GET", path, false, 401)
	}
	for _, action := range []string{"rotate", "revoke"} {
		path := "/api/volumes/alpha/mount-token/" + action
		call("POST", path, false, 401)
		call("POST", path, true, 400)
	}
	call("GET", "/api/monitoring?volume=unknown", true, 404)
	for _, external := range []bool{false, true} {
		s.externalMetadata = external
		var data monitoringResponse
		if err := json.Unmarshal([]byte(call("GET", "/api/monitoring", true, 200)), &data); err != nil {
			t.Fatal(err)
		}
		if data.Metadata != nil || data.SampledAt.IsZero() || data.Status != map[bool]string{true: "offline", false: "idle"}[external] {
			t.Fatalf("unexpected service state: %#v", data)
		}
	}
	file := filepath.Join(t.TempDir(), "djfs")
	if err := os.WriteFile(file, []byte("#!/bin/sh\necho private-credential\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s.runtime.CLI = file
	for _, path := range []string{"/api/client-binary", "/api/client-binary/info"} {
		if strings.Contains(call("GET", path, true, 404), "private-credential") {
			t.Fatal("wrapper disclosed")
		}
	}
}

func TestMountTokenGenerationIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, make([]byte, 32), 0600); err != nil {
		t.Fatal(err)
	}
	s := server{stateConfig: statestore.Config{KeyFile: path}}
	s.records.MountTokens = map[string]statestore.MountTokenState{}
	p := filesystem.Profile{Name: "alpha", MetaURL: "postgres://tester@local/db"}
	sign := func(uuid string) string {
		t.Helper()
		v, err := s.mountToken(p, uuid)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a, b := sign("alpha"), sign("beta")
	binding := mountTokenBinding(p, "alpha")
	s.records.MountTokens[binding] = statestore.MountTokenState{Generation: "first", Revoked: true}
	if v, err := s.mountToken(p, "alpha"); err != errMountTokenRevoked || v != "" {
		t.Fatal("revoked credential issued")
	}
	s.records.MountTokens[binding] = statestore.MountTokenState{Generation: "second"}
	if next := sign("alpha"); a == next || next != sign("alpha") || b != sign("beta") {
		t.Fatal("generation is not stable or not scoped to the volume identity")
	}
}
