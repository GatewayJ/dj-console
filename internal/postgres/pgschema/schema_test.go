package pgschema

import (
	"net/url"
	"strings"
	"testing"
)

func TestAddress(t *testing.T) {
	const base = "postgres://mount@db/tenant?application_name=mount%20test&connect_timeout=7&search_path=old&sslmode=require"
	got, err := Address(base, "test-volume")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(got)
	if u.Query().Get("search_path") != "jfs_test_volume" || u.Query().Get("application_name") != "mount test" || u.Query().Get("connect_timeout") != "7" || u.Query().Get("sslmode") != "require" {
		t.Fatal("lost mount settings")
	}
	same, err := Address(got, "test-volume")
	if err != nil || same != got {
		t.Fatal("schema address is not stable")
	}
}

func TestNumericSchemaName(t *testing.T) {
	u, err := Address("postgres://user@host/data", "111")
	if err != nil || !strings.Contains(u, "search_path=jfs_111") {
		t.Fatal("numeric volume must have its own schema")
	}
	if _, err := Address("postgres://user@host/data", "-111"); err == nil {
		t.Fatal("invalid volume accepted")
	}
}
