package console

import (
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func guideCommands(t *testing.T, g connectionGuide, label string) []guideCommand {
	t.Helper()
	for _, target := range g.Targets {
		if target.Label == label {
			return target.Commands
		}
	}
	t.Fatalf("missing guide target %q", label)
	return nil
}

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
	for _, label := range []string{"Linux", "macOS", "Windows", "Kubernetes CSI"} {
		cmd := guideCommands(t, g, label)
		if len(cmd) != 1 || strings.Contains(cmd[0].Text, "127.0.0.1") || !strings.Contains(cmd[0].Text, "public.example:80") || !strings.Contains(cmd[0].Text, "https://objects.example/bucket") || !strings.Contains(cmd[0].Text, "jfs_testvol") || !strings.Contains(cmd[0].Text, "verify-full") {
			t.Fatal("incorrect direct mount command")
		}
	}
	if !strings.Contains(guideCommands(t, g, "服务器本机")[0].Text, "127.0.0.1:5432") {
		t.Fatal("server mount should use local endpoint")
	}
	loopbackGuide := makeGuide(p, storage, "juicefs", deployment.Defaults{})
	fileGuide := makeGuide(p, jfsclient.Storage{Kind: "file"}, "juicefs", defaults)
	for _, label := range []string{"Linux", "macOS", "Windows"} {
		if len(guideCommands(t, loopbackGuide, label)) != 0 || len(guideCommands(t, fileGuide, label)) != 0 {
			t.Fatalf("%s should not receive an unreachable mount command", label)
		}
	}
	actual, err := exec.Command("sh", "-c", "printf '%s' "+shellValue(g.Password)).Output()
	if err != nil || string(actual) != g.Password {
		t.Fatal("password did not round trip")
	}
}

func TestGuideRemoteCSI(t *testing.T) {
	p := filesystem.Profile{Name: "testvol", MetaURL: "rediss://tenant@redis.example:6379/0", Auth: filesystem.Credentials{Password: "test/%@:'"}}
	g := makeGuide(p, jfsclient.Storage{Kind: "s3", Address: "https://storage.example/bucket"}, "juicefs", deployment.Defaults{})
	csi := guideCommands(t, g, "Kubernetes CSI")
	if len(guideCommands(t, g, "Linux")) != 1 || len(csi) != 1 {
		t.Fatal("direct routing")
	}
	uri, _ := url.Parse(p.MetaURL)
	uri.User = url.UserPassword("tenant", p.Auth.Password)
	if !strings.Contains(csi[0].Text, uri.String()) {
		t.Fatal("CSI password was not URL encoded")
	}
}

func TestGuideWorkspaceMountOptions(t *testing.T) {
	p := filesystem.Profile{Name: "shared", MetaURL: "redis://cache.example/0"}
	g := makeGuide(p, jfsclient.Storage{Kind: "s3", Address: "https://s3.example/vol"}, "/opt/bin/juicefs", deployment.Defaults{})
	for _, tc := range []struct{ label, buffer string }{
		{"Linux", "64"}, {"macOS", "300"}, {"Kubernetes CSI", "64"},
	} {
		cmd := guideCommands(t, g, tc.label)[0].Text
		for _, option := range []string{
			"attr-cache=1s", "entry-cache=1s", "dir-entry-cache=1s",
			"negative-entry-cache=0s", "open-cache=2s", "atime-mode=noatime", "buffer-size=" + tc.buffer,
			"max-uploads=20", "max-downloads=200", "prefetch=1", "writeback=false",
		} {
			want := "--" + option + " "
			if tc.label == "Kubernetes CSI" {
				want = "\n    - \"" + option + "\""
			}
			if !strings.Contains(cmd, want) {
				t.Errorf("%s missing %s", tc.label, option)
			}
		}
		if strings.Contains(cmd, "auto_cache") != (tc.label == "macOS") {
			t.Errorf("unexpected macFUSE options on %s", tc.label)
		}
	}
	host := guideCommands(t, g, "服务器本机")[0].Text
	if strings.Contains(host, "auto_cache") != (runtime.GOOS == "darwin") || runtime.GOOS == "linux" && !strings.Contains(host, "--entry-cache=1s") {
		t.Fatal("server command uses the wrong platform options")
	}
	if win := guideCommands(t, g, "Windows")[0].Text; strings.Contains(win, "auto_cache") || strings.Contains(win, "--attr-cache") {
		t.Fatal("unexpected POSIX options on Windows")
	}
}

func TestReadOnlyMountGuideCredentials(t *testing.T) {
	p := filesystem.Profile{Name: "guide-test", MountAccess: filesystem.MountReadOnly, DirectoryQuota: true, MetaURL: "postgres://reader@db.example/work", Auth: filesystem.Credentials{Password: "mount-password", AccessKey: "reader-key", SecretKey: "reader-secret", WriterSecret: "server-only-secret"}}
	guide := makeGuide(p, jfsclient.Storage{Kind: "s3", Address: "https://storage.example/volume"}, "juicefs", deployment.Defaults{})
	for _, target := range guide.Targets {
		text := target.Commands[0].Text
		flag := "--read-only"
		if target.Label == "Kubernetes CSI" {
			flag = "ReadOnlyMany"
		}
		if !strings.Contains(text, flag) || !strings.Contains(text, "reader-secret") || strings.Contains(text, p.Auth.WriterSecret) {
			t.Errorf("%s: wrong credentials or mount mode", target.Label)
		}
	}
	if !guide.DirectoryQuota {
		t.Error("missing delegated directory quota")
	}
}
