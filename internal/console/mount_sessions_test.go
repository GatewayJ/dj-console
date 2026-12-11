package console

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/statestore"
	"juicefs-console/internal/storageiam"
)

func TestMountLeaseProtectsInFlightOperation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := &mountSession{lastUsed: time.Now().Add(-2 * time.Minute), process: ctx, stop: cancel}
	if !m.acquire() || m.expire(time.Now()) {
		t.Fatal("session expired during an active request")
	}
	m.release()
	if m.expire(time.Now()) {
		t.Fatal("session expired immediately after request")
	}
	if !m.expire(time.Now().Add(2*time.Minute)) || ctx.Err() == nil || m.acquire() {
		t.Fatal("expired session still accepts work")
	}
}

func TestMountRegistrationCannotReintroduceReplacedConnection(t *testing.T) {
	old := filesystem.Profile{Name: "example", MetaURL: "postgres://reader@old/data"}
	next := old
	next.MetaURL = "postgres://reader@new/data"
	s := server{profiles: map[string]filesystem.Profile{"example": next}}
	m := &mountSession{process: t.Context()}
	if s.publishMount("old", m, old) {
		t.Fatal("published a worker on a superseded connection")
	}
	if !s.publishMount("new", m, next) {
		t.Fatal("current volume connection rejected")
	}
}

func TestReadOnlyGrantAndHandoff(t *testing.T) {
	_, access, hash, err := mountOptions([]byte(`{"ReadOnly":false}`), filesystem.MountReadOnly)
	if err != nil || access != storageiam.ReadOnly {
		t.Fatal("configured read-only access was lost", err)
	}
	sid, access, inherited, err := mountOptions([]byte(`{"Sid":125, "ReadOnly":true}`), filesystem.MountReadOnly)
	if err != nil || access != storageiam.ReadOnly || sid != 125 || hash != inherited {
		t.Fatal("read-only FUSE handoff changed its effective mount configuration", err)
	}
	_, access, _, err = mountOptions([]byte(`{"ReadOnly":true}`), filesystem.MountReadWrite)
	if err != nil || access != storageiam.ReadOnly {
		t.Fatal("read-only mount would receive writable object credentials", err)
	}
}

func TestMountAuthResponses(t *testing.T) {
	s := server{stateConfig: statestore.Config{KeyFile: filepath.Join(t.TempDir(), "missing")}, profiles: map[string]filesystem.Profile{"demo": {Name: "demo", MetaURL: "postgres://db.example/volume"}}}
	for _, tc := range []struct {
		name, authorization string
		status              int
	}{
		{"demo", "", 401}, {"missing", "Bearer uuid.mac", 401}, {"demo", "bearer uuid.mac", 503},
	} {
		r := httptest.NewRequest("POST", "https://console.example/mount", nil)
		r.SetPathValue("name", tc.name)
		r.Header.Set("Authorization", tc.authorization)
		w := httptest.NewRecorder()
		s.mountHTTP(w, r)
		if w.Code != tc.status || (w.Code == 401 && w.Header().Get("WWW-Authenticate") == "") || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: unexpected authentication response %d", tc.name, w.Code)
		}
	}
}

func TestRPCAllowsNativeVolumeNames(t *testing.T) {
	var s server
	for _, n := range []int{40, 41, 63, 64} {
		r := httptest.NewRequest("POST", "https://console.example/mount", nil)
		r.SetPathValue("name", strings.Repeat("v", n))
		r.SetPathValue("id", "unavailable")
		r.Header.Set("Authorization", "Bearer sample")
		w := httptest.NewRecorder()
		s.mountHTTP(w, r)
		if (n <= 63 && w.Code != 410) || (n == 64 && w.Code != 401) {
			t.Errorf("RPC lookup for name with %d characters returned %d", n, w.Code)
		}
	}
}
