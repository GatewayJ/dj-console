package console

import (
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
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
