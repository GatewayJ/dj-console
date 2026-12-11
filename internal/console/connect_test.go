package console

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/statestore"
)

func TestDeploymentAccountAndSavedConnection(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.json")
	password := rand.Text()
	configData, err := json.Marshal(map[string]any{"admin": map[string]string{"username": "owner", "password": password}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, configData, 0600); err != nil {
		t.Fatal(err)
	}
	key := sha256.Sum256([]byte(rand.Text()))
	keyfile := filepath.Join(dir, "key")
	if err := os.WriteFile(keyfile, key[:], 0600); err != nil {
		t.Fatal(err)
	}
	s := &server{}
	if err := s.configure(config); err != nil {
		t.Fatal(err)
	}
	s.stateConfig.KeyFile = keyfile
	cipher, err := s.credentialCipher()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.login("admin", password); ok {
		t.Fatal("unexpected admin")
	}
	if _, ok := s.login("owner", password); !ok {
		t.Fatal("owner rejected")
	}
	blob := cipher.Seal(nil, nil, []byte("test-secret"), []byte("first"))
	if _, err = cipher.Open(nil, nil, blob, []byte("second")); err == nil {
		t.Fatal("credentials opened for another volume")
	}
	if err = os.Remove(keyfile); err != nil {
		t.Fatal(err)
	}
	if _, err = s.credentialCipher(); err == nil {
		t.Fatal("missing encryption key replaced")
	}
}

func TestIndependentPasswordPreview(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	s := server{cipher: cipher, createDefaults: deployment.Defaults{MetaURL: "postgres://owner@db.example/files", Endpoints: []deployment.StorageEndpoint{{Name: "test"}}}}
	password, ticket, err := s.previewMountPassword("111")
	if err != nil || password == "" {
		t.Fatal("missing numeric volume preview")
	}
	got, err := s.passwordForCreate("111", ticket)
	if err != nil || got != password {
		t.Fatal("creation password differs from preview")
	}
	if _, err := s.passwordForCreate("112", ticket); err == nil {
		t.Fatal("accepted another volume's preview")
	}
	data, _ := json.Marshal(filesystem.Credentials{Password: password})
	s.records.Connections = map[string]statestore.Connection{"111": {Profile: filesystem.Profile{Name: "111", Independent: true}, Secret: cipher.Seal(nil, nil, data, []byte("111"))}}
	existing, _, err := s.previewMountPassword("111")
	if err != nil || existing != password {
		t.Fatal("retry changed the existing password")
	}
}

func TestNewVolumePermissionsAndRetry(t *testing.T) {
	s := server{createDefaults: deployment.Defaults{MetaURL: "postgres://owner@db.example/data", Endpoints: []deployment.StorageEndpoint{{Endpoint: "https://s3.example", AccessKey: "test", SecretKey: "test"}}}}
	in := externalInput{Name: "project", Mode: "format"}
	p, _, err := s.prepareConnection(in)
	if err != nil || p.MountAccess != filesystem.MountReadWrite || !p.Independent || p.DirectoryQuota {
		t.Fatalf("unexpected default permissions: %v", err)
	}
	in.MountAccess = filesystem.MountReadOnly
	in.DirectoryQuota = true
	reader, _, err := s.prepareConnection(in)
	if err != nil || !reader.DirectoryQuota || reader.Auth.WriterSecret == "" || reader.Auth.SecretKey == reader.Auth.WriterSecret {
		t.Fatal("read-only volume must have separate object credentials and support independent quota delegation")
	}
	if _, err := s.resumeFormatLocked(&reader, p, ""); err == nil {
		t.Fatal("changed permissions accepted on retry")
	}
	in.AccountMode = "shared"
	if _, _, err := s.prepareConnection(in); err == nil {
		t.Fatal("accepted shared account for restricted creation")
	}
}

func TestFormatAccountMode(t *testing.T) {
	endpoint := deployment.StorageEndpoint{Endpoint: "https://s3.example", AccessKey: "service", SecretKey: "storage-password"}
	s := server{createDefaults: deployment.Defaults{MetaURL: "postgres://volume-owner@db.example/metadata", MetaPassword: "primary-password", Endpoints: []deployment.StorageEndpoint{endpoint}}}
	for _, tc := range []struct {
		mode        string
		independent bool
	}{
		{"", true}, {"independent", true}, {"shared", false},
	} {
		p, u, err := s.prepareConnection(externalInput{Mode: "format", Name: "team-data", AccountMode: tc.mode})
		if err != nil {
			t.Fatal(err)
		}
		if p.Independent != tc.independent || u.Query().Get("search_path") != "jfs_team_data" || !p.ScopedS3 || p.Auth.AccessKey == endpoint.AccessKey || p.SchemaClaim == "" || p.Bucket != endpoint.Endpoint+"/team-data" {
			t.Errorf("incorrect volume registration for mode %q", tc.mode)
		}
		if tc.independent {
			if u.User.Username() == "volume-owner" || p.Auth.Password == s.createDefaults.MetaPassword || p.Auth.Password == "" || p.MountAccess != filesystem.MountReadWrite {
				t.Errorf("incorrect independent credentials for mode %q", tc.mode)
			}
		} else if u.User.Username() != "volume-owner" || p.Auth.Password != s.createDefaults.MetaPassword || p.MountAccess != "" {
			t.Error("shared volume must use the configured metadata login")
		}
	}
	for _, in := range []externalInput{
		{Mode: "format", AccountMode: "unknown"}, {Mode: "format", AccountMode: "shared", MountAccess: "read-only"},
		{Mode: "format", AccountMode: "shared", PasswordTicket: "ticket"}, {Mode: "format", AccountMode: "shared", DirectoryQuota: true},
		{Mode: "attach", AccountMode: "independent"},
	} {
		in.Name = "team-data"
		if _, _, err := s.prepareConnection(in); err == nil {
			t.Errorf("accepted invalid options for %q", in.AccountMode)
		}
	}
	enabled := false
	s.createDefaults.IndependentAccounts = &enabled
	in := externalInput{Mode: "format", Name: "team-data", AccountMode: "shared"}
	p, _, err := s.prepareConnection(in)
	if err != nil || !p.ScopedS3 || p.Auth.AccessKey == endpoint.AccessKey || p.Auth.SecretKey == endpoint.SecretKey {
		t.Fatal("shared database login must still use a dedicated storage account")
	}
	in.AccountMode = ""
	if _, _, err = s.prepareConnection(in); err == nil {
		t.Fatal("omitted mode must not implicitly select the primary account")
	}
}

func TestCreateAndAttachNameBoundaries(t *testing.T) {
	s := server{createDefaults: deployment.Defaults{MetaURL: "postgres://issuer@db/files", Endpoints: []deployment.StorageEndpoint{{Endpoint: "https://store.example"}}}}
	for _, n := range []int{2, 3, 40, 41, 63, 64} {
		name := strings.Repeat("v", n)
		attach := externalInput{Mode: "attach", Name: name, Tenant: "tenant", MetaURL: "postgres://reader@db/files"}
		_, _, err := s.prepareConnection(attach)
		if (err == nil) != (n >= 3 && n <= 63) {
			t.Errorf("attach name with %d characters: %v", n, err)
		}
		_, _, err = s.prepareConnection(externalInput{Mode: "format", AccountMode: accountShared, Tenant: "tenant", Name: name})
		if (err == nil) != (n >= 3 && n <= 40) {
			t.Errorf("format name with %d characters: %v", n, err)
		}
		attach.Name, attach.Tenant = "vol", name
		_, _, err = s.prepareConnection(attach)
		if (err == nil) != (n >= 3 && n <= 40) {
			t.Errorf("tenant with %d characters: %v", n, err)
		}
	}
}
