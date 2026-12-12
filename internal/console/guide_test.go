package console

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/postgres/statestore"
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
	storage := jfsclient.Setting{Storage: "s3", Bucket: "http://127.0.0.1:19500/bucket?token=private"}
	g := makeGuide(p, storage, "/opt/bin/djfs", defaults)
	if g.Password != "p'$&<>" || g.ClientStorage != "https://objects.example/bucket" {
		t.Fatal("invalid client credentials or bucket")
	}
	for _, label := range []string{"Linux", "macOS", "Windows", "Kubernetes CSI"} {
		cmd := guideCommands(t, g, label)
		if len(cmd) != 1 || strings.Contains(cmd[0].Text, "127.0.0.1") || !strings.Contains(cmd[0].Text, "public.example:80") || !strings.Contains(cmd[0].Text, "https://objects.example/bucket") || !strings.Contains(cmd[0].Text, "jfs_testvol") || !strings.Contains(cmd[0].Text, "verify-full") {
			t.Fatal("incorrect direct mount command")
		}
	}
	host := guideCommands(t, g, "服务器本机")[0].Text
	if !strings.Contains(host, "'/opt/bin/djfs' mount ") || !strings.Contains(host, "127.0.0.1:5432") {
		t.Fatal("server mount should use the configured executable and local endpoint")
	}
	loopbackGuide := makeGuide(p, storage, "djfs", deployment.Defaults{})
	fileGuide := makeGuide(p, jfsclient.Setting{Storage: "file"}, "djfs", defaults)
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
	g := makeGuide(p, jfsclient.Setting{Storage: "s3", Bucket: "https://storage.example/bucket"}, "djfs", deployment.Defaults{})
	csi := guideCommands(t, g, "Kubernetes CSI")
	if len(guideCommands(t, g, "Linux")) != 1 || len(csi) != 1 {
		t.Fatal("direct routing")
	}
	uri, _ := url.Parse(p.MetaURL)
	uri.User = url.UserPassword("tenant", p.Auth.Password)
	for _, tc := range []struct{ target, command string }{
		{"Linux", "'djfs' mount "}, {"macOS", "'djfs' mount "}, {"Windows", "djfs.exe mount "},
		{"Kubernetes CSI", "driver: csi.juicefs.com"},
	} {
		if !strings.Contains(guideCommands(t, g, tc.target)[0].Text, tc.command) {
			t.Errorf("%s guide missing %q", tc.target, tc.command)
		}
	}
	if !strings.Contains(csi[0].Text, uri.String()) {
		t.Fatal("CSI password was not URL encoded")
	}
}

func TestGuideWorkspaceMountOptions(t *testing.T) {
	p := filesystem.Profile{Name: "shared", MetaURL: "redis://cache.example/0"}
	g := makeGuide(p, jfsclient.Setting{Storage: "s3", Bucket: "https://s3.example/vol"}, "/opt/bin/djfs", deployment.Defaults{})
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
	guide := makeGuide(p, jfsclient.Setting{Storage: "s3", Bucket: "https://storage.example/volume"}, "djfs", deployment.Defaults{})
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

func TestTokenGuideUsesVolumeMountOptions(t *testing.T) {
	volume := filesystem.Profile{Name: "shared", MetaURL: "postgres://private.test/volume", MountAccess: filesystem.MountReadOnly}
	for _, target := range tokenGuideTargets(volume, "djfs://console.example/shared", "shared.token") {
		cmd := target.Commands[0].Text
		if !strings.Contains(cmd, "--read-only") || !strings.Contains(cmd, "--token-file") || !strings.Contains(cmd, "djfs://console.example/shared") || strings.Contains(cmd, "private.test") {
			t.Fatalf("%s guide contains incorrect mount arguments", target.Label)
		}
		mountCommand := "djfs mount "
		if target.Label == "Windows" {
			mountCommand = "djfs.exe mount "
		}
		if !strings.Contains(cmd, mountCommand) {
			t.Errorf("%s guide missing %q", target.Label, mountCommand)
		}
		if target.Label == "macOS" && !strings.Contains(cmd, "auto_cache") {
			t.Error("missing macFUSE cache option")
		}
	}
}

func TestUnmanagedStorageGuideRequiresExplicitDirectMode(t *testing.T) {
	metaURL := "postgres://manager@db.example/files"
	profile := filesystem.Profile{Name: "shared", MetaURL: metaURL, Auth: filesystem.Credentials{Password: "example-database-password"}}
	cli := filepath.Join(t.TempDir(), "djfs")
	command := `#!/bin/sh
[ "$#" -eq 2 ] && [ "$1" = config ] && [ "$2" = postgres://manager@db.example/files ] || exit 1
printf '%s' '{"Name":"shared","UUID":"uuid","Storage":"s3","Bucket":"https://other-storage.example/team"}'
`
	if err := os.WriteFile(cli, []byte(command), 0700); err != nil {
		t.Fatal(err)
	}
	s := server{runtime: &jfsclient.Runner{CLI: cli}, profiles: map[string]filesystem.Profile{"shared": profile}}
	for _, direct := range []bool{false, true} {
		path := "/api/volumes/shared/mount-guide"
		if direct {
			path += "?mode=direct"
		}
		r := httptest.NewRequest("GET", path, nil)
		r.SetPathValue("name", "shared")
		w := httptest.NewRecorder()
		s.mountGuide(w, r)
		var result struct {
			Password, MetaURL, RPCUnavailable string
			CanSelectDirect                   bool
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || !result.CanSelectDirect {
			t.Fatalf("could not read mount guide in mode direct=%v", direct)
		}
		if direct {
			if result.Password != profile.Auth.Password || result.MetaURL != metaURL {
				t.Error("missing direct guide for the existing deployment")
			}
		} else if result.RPCUnavailable == "" || strings.Contains(w.Body.String(), profile.Auth.Password) || strings.Contains(w.Body.String(), metaURL) {
			t.Error("default guide must report the missing managed storage endpoint without credentials")
		}
	}
}

func TestDirectMinioGuideUsesNativeShardRegion(t *testing.T) {
	p := filesystem.Profile{Name: "shared", MetaURL: "postgres://reader@db.example/files"}
	d := deployment.Defaults{Endpoints: []deployment.StorageEndpoint{{Endpoint: "http://minio:9000", ClientEndpoint: "https://objects.example"}}}
	f := jfsclient.Setting{Storage: "minio", Bucket: "minio:9000/minio/team-%d?region=eu-west-1", Shards: 2}
	g := makeGuide(p, f, "djfs", d)
	for _, label := range []string{"Linux", "macOS", "Windows", "Kubernetes CSI"} {
		cmd := guideCommands(t, g, label)
		if len(cmd) != 1 || !strings.Contains(cmd[0].Text, "https://objects.example/team-%d?region=eu-west-1") {
			t.Errorf("%s direct mount lost the public shard address or region", label)
		}
	}
}

func TestTokenGuideWithoutCredentials(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "djfs")
	p := filesystem.Profile{
		Name: "shared", MetaURL: "postgres://manager@private.test/files", MountAccess: filesystem.MountReadOnly,
		Auth: filesystem.Credentials{Password: "db-password"},
	}
	s := server{
		runtime:  &jfsclient.Runner{CLI: cli},
		profiles: map[string]filesystem.Profile{p.Name: p},
		createDefaults: deployment.Defaults{Endpoints: []deployment.StorageEndpoint{{
			Endpoint: "https://issuer.example", ClientEndpoint: "https://public.example",
			AccessKey: "issuer-access", SecretKey: "issuer-secret",
		}}},
	}
	s.stateConfig.KeyFile = filepath.Join(dir, "key")
	// Leave the signing key absent until an explicit download is requested.
	writeSetting := func(storage string) {
		t.Helper()
		command := `#!/bin/sh
printf '%s' '{"Name":"shared","UUID":"uuid","Storage":"` + storage + `","Bucket":"https://issuer.example/mybucket"}'
`
		if err := os.WriteFile(cli, []byte(command), 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(path string, status int) []byte {
		t.Helper()
		method := "GET"
		if path == "mount-token" {
			method = "POST"
		}
		r := httptest.NewRequest(method, "https://console.example/api/volumes/shared/"+path, nil)
		r.SetPathValue("name", p.Name)
		w := httptest.NewRecorder()
		if method == "POST" {
			s.issueMountToken(w, r)
		} else {
			s.mountGuide(w, r)
		}
		if w.Code != status {
			t.Fatalf("%s status %d, expected %d", path, w.Code, status)
		}
		return w.Body.Bytes()
	}
	checkSafe := func() rpcGuide {
		t.Helper()
		raw := run("mount-guide?mode=token", 200)
		for _, secret := range []string{`"Token":`, p.Auth.Password, "private.test", "issuer.example", "issuer-access", "issuer-secret", "META_PASSWORD"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("unexpected credential or private address in guide: %s", secret)
			}
		}
		var g rpcGuide
		if err := json.Unmarshal(raw, &g); err != nil {
			t.Fatal(err)
		}
		if !g.CanSelectDirect || g.UUID != "uuid" || !g.TLS {
			t.Fatal("missing direct option, volume identity, or TLS state")
		}
		return g
	}
	writeSetting("file")
	if g := checkSafe(); g.RPCUnavailable == "" || len(g.Targets) != 0 {
		t.Fatal("unsupported storage should require explicit direct mode")
	}
	writeSetting("s3")
	for _, session := range []struct {
		key, name, uuid string
		closed          bool
	}{
		{"active", p.Name, "uuid", false},
		{"previous", p.Name, "old-uuid", false},
		{"other", "another-volume", "uuid", false},
		{"closed", p.Name, "uuid", true},
	} {
		s.mounts.sessions.Store(session.key, &mountSession{
			setting: jfsclient.Setting{Name: session.name, UUID: session.uuid},
			closed:  session.closed, process: t.Context(),
		})
	}
	g := checkSafe()
	if g.ActiveRPC != 1 {
		t.Fatalf("active RPC mounts = %d, want 1", g.ActiveRPC)
	}
	if g.ClientMetaURL != "djfs://console.example/shared" || g.ClientStorage != "https://public.example/mybucket" || g.MountAccess != filesystem.MountReadOnly || g.TokenFile != "shared.token" || len(g.Targets) != 3 || g.STSMode != "storage" || g.STSWarning != "" || g.TokenRevoked {
		t.Fatalf("unexpected public guide: %+v", g)
	}
	if err := os.WriteFile(s.stateConfig.KeyFile, make([]byte, 32), 0600); err != nil {
		t.Fatal(err)
	}
	var old rpcGuide
	var downloaded mountCredential
	if json.Unmarshal(run("mount-guide", 200), &old) != nil || json.Unmarshal(run("mount-token", 200), &downloaded) != nil || old.Token == "" || old.Token != downloaded.Token || downloaded.URL != g.ClientMetaURL {
		t.Fatal("legacy guide and explicit download must agree")
	}
	s.records.MountTokens = map[string]statestore.MountTokenState{mountTokenBinding(p, "uuid"): {Revoked: true}}
	if g := checkSafe(); !g.TokenRevoked || g.RPCUnavailable != "" {
		t.Fatal("revoked token must remain manageable")
	}
	run("mount-token", 409)
	run("mount-guide?mode=invalid", 400)
}
