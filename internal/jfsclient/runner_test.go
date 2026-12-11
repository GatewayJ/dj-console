package jfsclient

import (
	"slices"
	"strings"
	"testing"

	"juicefs-console/internal/filesystem"
)

func TestRestoreOutput(t *testing.T) {
	b := commandOutput{tail: tail{limit: 30}, restore: true}
	b.Write([]byte("<WARNING>: The latency to database is too high\n"))
	if b.failed {
		t.Fatal("unrelated warning marked restore failed")
	}
	b.Write([]byte("<WAR"))
	b.Write([]byte("NING>: restore 1-file: target already exists\n"))
	b.Write([]byte(strings.Repeat("done", 64)))
	if !b.failed {
		t.Fatal("restore conflict was lost when output was truncated")
	}
}

func TestReadOnlyEnvironmentCredentials(t *testing.T) {
	t.Setenv("TEST_MOUNT_AK", "reader-key")
	t.Setenv("TEST_MOUNT_SK", "reader-secret")
	p := filesystem.Profile{MountAccess: filesystem.MountReadOnly, AccessKeyEnv: "TEST_MOUNT_AK", SecretKeyEnv: "TEST_MOUNT_SK"}
	env := childEnv(p)
	if !slices.Contains(env, "AWS_ACCESS_KEY_ID=reader-key") || !slices.Contains(env, "AWS_SECRET_ACCESS_KEY=reader-secret") || slices.Contains(env, "ACCESS_KEY=reader-key") {
		t.Fatal("read-only static profile did not select the AWS reader credentials")
	}
}
