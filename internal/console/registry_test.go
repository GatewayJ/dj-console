package console

import (
	"context"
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
	p := filesystem.Profile{Name: "registered", Tenant: "tenant", MetaURL: "postgres://owner@host/database", BucketClaim: "claim"}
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
