package storageiam

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	iampolicy "github.com/minio/pkg/v3/policy"
)

func TestFailedAccountLookupPreventsCreation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s after failed account lookup", r.Method)
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	issuer, err := New(server.URL, Account{"admin", "adminpassword"})
	if err != nil {
		t.Fatal(err)
	}
	err = issuer.Ensure(context.Background(), "alice", Account{"volumekey", "volumepassword"}, ReadWrite)
	if err == nil {
		t.Fatal("expected failed account lookup")
	}
}

func TestReaderPolicy(t *testing.T) {
	p := volumePolicy("team", ReadOnly)
	for _, s := range p.Statement {
		for _, a := range s.Action {
			if a != "s3:GetBucketLocation" && a != "s3:ListBucket" && a != "s3:GetObject" {
				t.Fatalf("unexpected reader action %s", a)
			}
		}
	}
}

func TestCreateBucketPermissionIsLimitedToFormat(t *testing.T) {
	const volume = "team-data"
	for _, access := range []Access{ReadOnly, ReadWrite, Format} {
		document, err := json.Marshal(volumePolicy(volume, access))
		if err != nil {
			t.Fatal(err)
		}
		// The MinIO policy parser also checks which conditions each S3 action accepts.
		parsed, err := iampolicy.ParseConfig(bytes.NewReader(document))
		if err != nil {
			t.Fatal(err)
		}
		for _, bucket := range []string{volume, "other-team"} {
			allowed := parsed.IsAllowed(iampolicy.Args{Action: iampolicy.CreateBucketAction, BucketName: bucket})
			if allowed != (access == Format && bucket == volume) {
				t.Fatalf("access=%v bucket=%q: unexpected CreateBucket permission %v", access, bucket, allowed)
			}
		}
	}
}
