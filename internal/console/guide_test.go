package console

import (
	"net/url"
	"os/exec"
	"strings"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func TestGuideLoopback(t *testing.T) {
	p := filesystem.Profile{Name: "testvol", MetaURL: "postgres://mount@127.0.0.1:5432/testvol", MetaPasswordEnv: "TEST_GUIDE_PASSWORD"}
	t.Setenv(p.MetaPasswordEnv, "p'$&<>")
	defaults := deployment.Defaults{MetaURL: "postgres://owner@127.0.0.1:5432/testvol", ClientMetaEndpoint: "postgres://public.example:80?sslmode=verify-full", Endpoints: []deployment.StorageEndpoint{{Endpoint: "http://127.0.0.1:19500", ClientEndpoint: "https://objects.example"}}}
	p.MetaURL += "?search_path=jfs_testvol&sslmode=disable"
	storage := jfsclient.StorageEndpoint("s3", "http://127.0.0.1:19500/bucket?token=private")
	g := makeGuide(p, storage, "/opt/bin/juicefs", defaults)
	if g.Password != "p'$&<>" || g.ClientStorage != "https://objects.example/bucket" {
		t.Fatal("invalid client credentials or bucket")
	}
	for _, i := range []int{0, 1, 3} {
		cmd := g.Targets[i].Commands
		if len(cmd) != 1 || strings.Contains(cmd[0].Text, "127.0.0.1") || !strings.Contains(cmd[0].Text, "public.example:80") || !strings.Contains(cmd[0].Text, "https://objects.example/bucket") || !strings.Contains(cmd[0].Text, "jfs_testvol") || !strings.Contains(cmd[0].Text, "verify-full") {
			t.Fatal("incorrect direct mount command")
		}
	}
	if !strings.Contains(g.Targets[2].Commands[0].Text, "127.0.0.1:5432") {
		t.Fatal("server mount should use local endpoint")
	}
	if len(makeGuide(p, storage, "juicefs", deployment.Defaults{}).Targets[0].Commands) != 0 {
		t.Fatal("unmapped loopback on client")
	}
	actual, err := exec.Command("sh", "-c", "printf '%s' "+shellValue(g.Password)).Output()
	if err != nil || string(actual) != g.Password {
		t.Fatal("password did not round trip")
	}

	if len(makeGuide(p, jfsclient.Storage{Kind: "file"}, "juicefs", defaults).Targets[0].Commands) != 0 {
		t.Fatal("file backend should be mounted on its host")
	}
}

func TestGuideRemoteCSI(t *testing.T) {
	p := filesystem.Profile{Name: "testvol", MetaURL: "rediss://tenant@redis.example:6379/0", Auth: filesystem.Credentials{Password: "test/%@:'"}}
	g := makeGuide(p, jfsclient.Storage{Kind: "s3", Address: "https://storage.example/bucket"}, "juicefs", deployment.Defaults{})
	if len(g.Targets[0].Commands) != 1 || len(g.Targets[3].Commands) != 1 {
		t.Fatal("direct routing")
	}
	uri, _ := url.Parse(p.MetaURL)
	uri.User = url.UserPassword("tenant", p.Auth.Password)
	if !strings.Contains(g.Targets[3].Commands[0].Text, uri.String()) {
		t.Fatal("CSI password was not URL encoded")
	}
}
