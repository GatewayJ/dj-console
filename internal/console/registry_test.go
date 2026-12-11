package console

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/statestore"
)

func TestExistingSharedProfilePassword(t *testing.T) {
	s := server{createDefaults: deployment.Defaults{MetaURL: "postgres://shared@localhost/files", MetaPassword: "configured"}}
	p := filesystem.Profile{MetaURL: "postgres://shared@localhost/files?search_path=jfs_test", MetaPasswordEnv: "META_PASSWORD"}
	if got := s.resolveMetadataPassword(p); got.Auth.Password != "configured" || got.MetaPasswordEnv != "" {
		t.Fatal("shared credential unavailable")
	}
	p.MetaURL = "postgres://other@localhost/files"
	if got := s.resolveMetadataPassword(p); got.Auth.Password != "" {
		t.Fatal("credential crossed login boundary")
	}
}

func TestCompletedFormatWithoutJobHistory(t *testing.T) {
	p := filesystem.Profile{Name: "registered", Tenant: "tenant", MetaURL: "postgres://owner@host/database", SchemaClaim: "claim"}
	s := server{records: statestore.Catalog{Connections: map[string]statestore.Connection{
		p.Name: {Profile: p, Initialized: true},
	}}}
	id, err := s.resumeFormatLocked(&p, p, "")
	if err != nil || id == "" || len(s.jobList) != 1 || s.jobList[0].State != "succeeded" {
		t.Fatal("completed registration should be reusable after restart")
	}
	second, err := s.resumeFormatLocked(&p, p, "")
	if err != nil || second != id || len(s.jobList) != 1 {
		t.Fatal("repeat submission should return the same current job")
	}
	if err := s.finishRegistration(context.Background(), filesystem.Profile{Name: "configured"}, "format"); err != nil {
		t.Fatal(err)
	}
}

func TestExistingPrefixedVolumeMountToken(t *testing.T) {
	key := make([]byte, 32)
	keyPath := filepath.Join(t.TempDir(), "signing-key")
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	s := server{stateConfig: statestore.Config{KeyFile: keyPath}}
	p := filesystem.Profile{Name: "alpha", MetaURL: "postgres://volume@db/files?search_path=work&table_prefix=alpha"}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("dj-console/mount/v1\x00alpha\x00postgres://db/files?work\x00uuid"))
	want := "uuid." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	got, err := s.mountToken(p, "uuid")
	if err != nil || got != want {
		t.Fatal("existing volume token changed", err)
	}
}
