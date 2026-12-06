package rustfsiam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBucketPerFilesystem(t *testing.T) {
	for _, service := range []string{"https://storage.example", "https://storage.example/old-bucket/"} {
		for _, name := range []string{"alice", "bob"} {
			got, err := BucketURL(service, name)
			if err != nil || got != "https://storage.example/jfs-"+name {
				t.Fatalf("BucketURL(%q, %q) = %q, %v", service, name, got, err)
			}
		}
	}
}

func TestFailedAccountLookupPreventsCreation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s after failed account lookup", r.Method)
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	err := Ensure(context.Background(), server.URL+"/jfs-alice", "alice", "claim", "", Account{}, Account{}, false)
	if err == nil {
		t.Fatal("expected failed account lookup")
	}
}

func TestReaderPolicy(t *testing.T) {
	p := volumePolicy("jfs-team", "team", true)
	for _, s := range p.Statement {
		for _, a := range s.Action {
			if a != "s3:GetBucketLocation" && a != "s3:ListBucket" && a != "s3:GetObject" {
				t.Fatalf("unexpected reader action %s", a)
			}
		}
	}
}
