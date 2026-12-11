package console

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/postgres/statestore"
	"juicefs-console/internal/storageiam"
)

func TestMountDirectoryFencesPreviousInstance(t *testing.T) {
	dir := t.TempDir()
	first, err := openMountRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := openMountRecords(dir); err == nil {
		second.close()
		t.Fatal("second Console acquired active mount directory")
	}
	first.close()
	second, err := openMountRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer second.close()
	id := rand.Text()
	if err = second.write(id, []byte("current")); err != nil {
		t.Fatal(err)
	}
	first.remove(id)
	if err = first.write(id, []byte("old")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("stale Console wrote to current record: %v", err)
	}
	got, err := os.ReadFile(second.filename(id))
	if err != nil || string(got) != "current" {
		t.Fatal("stale Console removed or overwrote live mount")
	}
}

func TestRestoreOriginalMountWorker(t *testing.T) {
	dir, err := os.MkdirTemp("", "djfs-m-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	keyPath := filepath.Join(dir, "key")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	files, err := openMountRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer files.close()
	p := filesystem.Profile{Name: "test-volume", Tenant: "tenant", MetaURL: "postgres://reader@db/vol"}
	ctx, cancel := context.WithCancel(t.Context())
	s := server{ctx: ctx, mountFiles: files, stateConfig: statestore.Config{KeyFile: keyPath}, profiles: map[string]filesystem.Profile{p.Name: p}, runtime: &jfsclient.Runner{}, createDefaults: deployment.Defaults{Endpoints: []deployment.StorageEndpoint{{Endpoint: "https://objects.example"}}}}
	defer func() { cancel(); s.mounts.wait() }()
	s.cipher, err = s.credentialCipher()
	if err != nil {
		t.Fatal(err)
	}
	setting := jfsclient.Setting{Name: p.Name, UUID: "original-uuid", Storage: "s3", Bucket: "https://objects.example/bucket"}
	binding, err := s.createDefaults.MountStorage(setting.Storage, setting.Bucket, 0)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.mountToken(p, setting.UUID)
	if err != nil {
		t.Fatal(err)
	}
	id := rand.Text()
	r := mountRecord{Setting: setting, Token: sha256.Sum256([]byte(token)), ProfileHash: s.mountProfileHash(p), WorkerKey: rand.Text(), Storage: binding, Access: storageiam.ReadOnly}
	if err := s.saveMount(id, r); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(files.filename(id))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("mount record permissions", err)
	}
	disk, err := os.ReadFile(files.filename(id))
	if err != nil || bytes.Contains(disk, []byte(r.WorkerKey)) || bytes.Contains(disk, []byte(setting.UUID)) {
		t.Fatal("mount record is not encrypted", err)
	}
	var probes atomic.Int32
	permit := make(chan struct{})
	worker := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/worker-state" || q.Header.Get("X-Djfs-Worker-Key") != r.WorkerKey {
			http.Error(w, "private", 401)
			return
		}
		if q.Method == http.MethodPatch {
			probes.Add(1)
			return
		}
		if q.Method == http.MethodGet {
			select {
			case <-permit:
			case <-q.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Protocol": 1, "Bucket": setting.Bucket, "Format": setting, "Handoff": uint64(37)})
		}
	})}
	l, err := net.Listen("unix", files.socket(id))
	if err != nil {
		t.Fatal(err)
	}
	go worker.Serve(l)
	defer worker.Close()
	if err = s.restoreMounts(ctx); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "https://console.example/recover", nil)
	req.SetPathValue("op", "recover")
	req.SetPathValue("id", id)
	req.SetPathValue("name", p.Name)
	req.Header.Set("Authorization", "Bearer "+token)
	pending := httptest.NewRecorder()
	s.mountHTTP(pending, req)
	if pending.Code != 503 || pending.Header().Get("X-Djfs-Unsent") != "1" {
		t.Fatal("missing pending worker response", pending.Code)
	}
	handoff := httptest.NewRecorder()
	s.resumeMount(ctx, handoff, p, setting.UUID, token, 37, r.ConfigHash, "client-handoff-secret", nil)
	if handoff.Code != 503 || handoff.Header().Get("X-Djfs-Unsent") != "1" {
		t.Fatal("handoff lost mount during recovery", handoff.Code)
	}
	if snapshot := s.mountSnapshot(); snapshot.Recovering != 1 || snapshot.Active != 0 || snapshot.Sessions[0].State != "recovering" {
		t.Fatalf("pending session missing from monitor: %+v", snapshot)
	}
	close(permit)
	deadline := time.After(5 * time.Second)
	for {
		if _, ok := s.mounts.sessions.Load(id); ok && s.mountSnapshot().Recovered == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("worker was not recovered")
		case <-time.After(10 * time.Millisecond):
		}
	}
	got, ok := s.mounts.sessions.Load(id)
	if !ok || got.(*mountSession).handoff.Load() != 37 || got.(*mountSession).access != storageiam.ReadOnly {
		t.Fatal("failed to restore original worker")
	}
	snapshot := s.mountSnapshot()
	if snapshot.Recovering != 0 || snapshot.Active != 1 || snapshot.Recovered != 1 || snapshot.LastRecovery.IsZero() || !snapshot.Sessions[0].RecoveredAt.Equal(snapshot.LastRecovery) || probes.Load() != 0 {
		t.Fatalf("invalid restored session metrics: %+v", snapshot)
	}
	response := httptest.NewRecorder()
	s.mountHTTP(response, req)
	if response.Code != 200 || !bytes.Contains(response.Body.Bytes(), []byte(id)) || probes.Load() != 1 {
		t.Fatalf("recovery probe failed, status %d", response.Code)
	}
	cancel()
	s.mounts.wait()
	if _, err = os.Stat(files.filename(id)); err != nil {
		t.Fatal("graceful stop removed session", err)
	}
	// A privileged connection change revokes this record even when the volume name and UUID match.
	p.MetaURL = "postgres://reader@another/vol"
	s.profiles[p.Name] = p
	if err = s.restoreMount(t.Context(), id, r); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(files.filename(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("replaced volume still has a reconnectable session")
	}
	if snapshot := s.mountSnapshot(); snapshot.RecoveryFailures != 1 || snapshot.Recovered != 1 {
		t.Fatalf("rejected recovery was not counted: %+v", snapshot)
	}
}
