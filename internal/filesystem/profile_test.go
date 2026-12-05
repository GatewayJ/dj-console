package filesystem

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProfileJSONKeepsCatalogCredentialsSeparate(t *testing.T) {
	p := Profile{Name: "test-volume", Auth: Credentials{Password: "sample-db-password", AccessKey: "sample-access-key", SecretKey: "sample-secret-key"}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sample-") {
		t.Fatal("profile JSON contains credentials")
	}
	var restored Profile
	if err = json.Unmarshal(raw, &restored); err != nil || restored.Name != p.Name || restored.Auth != (Credentials{}) {
		t.Fatal("invalid catalog profile round trip")
	}
}
