package console

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/postgres/statestore"
	"juicefs-console/internal/storageiam"
)

func TestMountSnapshotIssuer(t *testing.T) {
	var calls atomic.Int32
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			http.Error(w, "private issuer failure", http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>temporary-key</AccessKeyId><SecretAccessKey>temporary-secret</SecretAccessKey><SessionToken>temporary-token</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`)
	}))
	defer issuer.Close()
	e := deployment.StorageEndpoint{
		Endpoint: "https://objects.example", ClientEndpoint: "https://client.example",
		AccessKey: "service-key", SecretKey: "service-secret",
		STS: storageiam.STSConfig{Endpoint: issuer.URL, Region: "eu-west-1", RoleARN: "arn:aws:iam::123456789012:role/private"},
	}
	s := server{ctx: t.Context(), createDefaults: deployment.Defaults{Endpoints: []deployment.StorageEndpoint{e}}}
	record := mountRecord{WorkerKey: "private-worker-key", Setting: jfsclient.Setting{Name: "volume", Storage: "s3", Bucket: "private-raw-url"},
		Token: sha256.Sum256([]byte("private-volume-token")), Access: storageiam.ReadWrite,
		Storage: deployment.MountStorage{Endpoint: e.Endpoint, Buckets: []string{"team-bucket"}}}
	m := s.newMountSession("private-id", &jfsclient.MountWorker{Context: t.Context()}, record)
	m.probe = func(context.Context) error { return nil }
	s.mounts.sessions.Store("private-id", m)
	for i, want := range []int{http.StatusOK, http.StatusBadGateway, http.StatusNotFound} {
		op := "sts"
		if want == http.StatusNotFound {
			op = "snapshot"
		}
		req := httptest.NewRequest(http.MethodPost, "https://console/mount/v1/volume/private-id/"+op, nil)
		req.Header.Set("Authorization", "Bearer private-volume-token")
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("request %d: HTTP %d, expected %d", i, w.Code, want)
		}
	}
	out := s.mountSnapshot()
	if out.Active != 1 || out.Recovering != 0 || len(out.Sessions) != 1 || len(out.Storage) != 1 || calls.Load() != 2 {
		t.Fatalf("unexpected issuance or session totals: %+v", out)
	}
	service := out.Storage[0]
	if service.Active != 1 || service.STSMode != "custom" || !service.STSConfigured || len(service.Volumes) != 1 || !slices.Equal(service.Volumes[0].Buckets, []string{"team-bucket"}) {
		t.Fatal("wrong storage binding", service)
	}
	item := out.Sessions[0]
	if item.Ref != jfsclient.MetadataSessionRef(record.WorkerKey) || item.Access != "read-write" || item.State != "active" {
		t.Fatal("wrong session metadata", item)
	}
	for _, stats := range []stsSnapshot{item.STS, out.STS, service.STS} {
		if stats.Issued != 1 || stats.Failed != 1 || stats.LastIssued.IsZero() || stats.LastFailure.Before(stats.LastIssued) || stats.Expires.Year() != 2099 {
			t.Fatal("wrong STS totals", stats)
		}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{item.Ref, "private-", "service-key", "service-secret", "temporary-", "arn:aws", "private issuer failure"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("monitor leaked %s", secret)
		}
	}
	s.mounts.sessions.Delete("private-id")
	out = s.mountSnapshot()
	if out.Active != 0 || out.STS.Issued != 1 || !out.STS.Expires.IsZero() || out.Storage[0].STS.Failed != 1 || !out.Storage[0].STS.Expires.IsZero() {
		t.Fatal("closed session retained an expiration or lost totals", out)
	}
}

func TestMountSnapshotConcurrentRefresh(t *testing.T) {
	const endpoint = "https://objects.example"
	s := server{createDefaults: deployment.Defaults{Endpoints: []deployment.StorageEndpoint{{Endpoint: endpoint}}}}
	m := &mountSession{setting: jfsclient.Setting{Name: "team"}, storage: deployment.MountStorage{Endpoint: endpoint, Buckets: []string{"team-a", "team-b"}}, process: t.Context(), lastUsed: time.Now().Add(-30 * time.Second)}
	now := time.Now().UTC()
	previous := m.lastUsed
	m.streamCancel[2] = func() {}
	s.mounts.sessions.Store("current", m)
	s.mounts.pending.Store("current", mountRecord{Setting: m.setting})
	s.mounts.pending.Store("restoring", mountRecord{Setting: jfsclient.Setting{Name: "other"}})
	s.observeSTS(m, "team-a", now.Add(time.Minute))
	s.observeSTS(m, "team-b", now.Add(2*time.Minute))
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			for range 40 {
				s.observeSTS(m, "team-a", now.Add(time.Hour))
				s.observeSTS(m, "team-b", time.Time{})
			}
		})
	}
	for range 40 {
		_ = s.mountSnapshot()
	}
	wg.Wait()
	got := s.mountSnapshot()
	if got.Active != 1 || got.Recovering != 1 || len(got.Sessions) != 2 || got.Sessions[0].State != "recovering" {
		t.Fatal("pending/live overlap", got)
	}
	item := got.Sessions[1]
	if item.Access != "read-only" || item.ReadStreams != 1 || !item.LastActivity.Equal(previous) || m.inFlight != 0 {
		t.Fatal("session changed during snapshot", item)
	}
	for _, stats := range []stsSnapshot{got.STS, item.STS, got.Storage[0].STS} {
		if stats.Issued != 202 || stats.Failed != 200 || !stats.Expires.Equal(now.Add(2*time.Minute)) {
			t.Fatal("wrong shard aggregation", stats)
		}
	}
	if len(m.metrics.expires) != 2 {
		t.Fatal("per-shard state grew during refresh")
	}
	got.Storage[0].Volumes[0].Buckets[0] = "changed"
	if m.storage.Buckets[0] != "team-a" {
		t.Fatal("snapshot retained live bucket references")
	}
}

func TestMountSnapshotRegisteredStorage(t *testing.T) {
	const endpoint = "https://objects.example"
	s := server{createDefaults: deployment.Defaults{Endpoints: []deployment.StorageEndpoint{
		{Endpoint: endpoint, AccessKey: "user", SecretKey: "secret"},
		{Endpoint: "https://s3.eu-west-1.amazonaws.com", AccessKey: "user", SecretKey: "secret"},
	}}, profiles: map[string]filesystem.Profile{
		"removed":    {MetaURL: "postgres://db", Storage: "s3", Bucket: endpoint + "/retired"},
		"registered": {MetaURL: "postgres://db", Storage: "s3", Bucket: endpoint + "/team-data"},
		"unmatched":  {MetaURL: "postgres://db", Storage: "s3", Bucket: "https://unmanaged.example/private?signature=private-content"},
	}}
	s.records = statestore.Catalog{RetiredProfiles: map[string]string{"removed": "legacy"}, Connections: map[string]statestore.Connection{
		"attached": {Profile: filesystem.Profile{MetaURL: "postgres://db"}},
	}}
	got := s.mountSnapshot()
	if got.Active != 0 || len(got.Storage) != 2 || len(got.UnboundVolumes) != 2 || got.UnboundVolumes[0].Name != "attached" || got.UnboundVolumes[1].Name != "unmatched" || strings.Contains(got.UnboundVolumes[1].Reason, "private") {
		t.Fatal("wrong binding status", got)
	}
	service := got.Storage[0]
	if service.STSMode != "storage" || !service.STSConfigured || service.STSEndpoint != endpoint || len(service.Volumes) != 1 || service.Volumes[0].Name != "registered" {
		t.Fatal("missing configured volume", service)
	}
	if mode, warning := mountSTSConfig(s.createDefaults.Endpoints[1]); mode != "aws" || !strings.Contains(warning, "sts.role_arn") || got.Storage[1].STSConfigured {
		t.Fatal("missing AWS role warning", mode, warning)
	}
}

func TestMountSnapshotReconfiguredIssuer(t *testing.T) {
	s := server{}
	for i := range 8 {
		endpoint := "https://" + string(rune('a'+i)) + ".storage.example"
		s.createDefaults.Endpoints = []deployment.StorageEndpoint{{Endpoint: endpoint}}
		m := &mountSession{storage: deployment.MountStorage{Endpoint: endpoint}}
		s.observeSTS(m, "team-bucket", time.Now().Add(time.Hour))
		if len(s.mounts.metrics.byEndpoint) != 1 {
			t.Fatal("retired issuer metrics retained")
		}
	}
	s.observeSTS(&mountSession{storage: deployment.MountStorage{Endpoint: "https://retired.example"}}, "team-bucket", time.Time{})
	out := s.mountSnapshot()
	if len(s.mounts.metrics.byEndpoint) != 1 || out.STS.Issued != 8 || out.STS.Failed != 1 || out.Storage[0].STS.Issued != 1 || out.Storage[0].STS.Failed != 0 {
		t.Fatalf("mixed global and endpoint counters after changing issuers: %+v", out)
	}
}
