package console

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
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
	s := server{cipher: cipher, createDefaults: deployment.Defaults{Endpoints: []deployment.StorageEndpoint{{Name: "test"}}}}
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
	s.records.Connections = map[string]savedConnection{"111": {Profile: filesystem.Profile{Name: "111", Independent: true}, Secret: cipher.Seal(nil, nil, data, []byte("111"))}}
	existing, _, err := s.previewMountPassword("111")
	if err != nil || existing != password {
		t.Fatal("retry changed the existing password")
	}
}
