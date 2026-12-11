//go:build !nos3

package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/juicedata/juicefs/pkg/object"
)

// The first credential falls inside the early-refresh window. The following
// request must sign with the replacement. Later requests share the cached value.
func TestDJFSRefreshOnS3Requests(t *testing.T) {
	for _, kind := range []string{"s3", "minio"} {
		t.Run(kind, func(t *testing.T) { verifyCredentialRefresh(t, kind) })
	}
}

func verifyCredentialRefresh(t *testing.T, kind string) {
	t.Helper()
	var issues atomic.Int32
	sts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer volume-token" || r.URL.Path != "/mount/v1/test/session/sts" || r.URL.Query().Get("shard") != "2" {
			t.Error("invalid STS request")
			http.Error(w, "unauthorized", 401)
			return
		}
		index := issues.Add(1)
		expires := time.Now().Add(time.Hour)
		if index == 1 {
			expires = time.Now().Add(5 * time.Second)
		}
		_ = json.NewEncoder(w).Encode(aws.Credentials{AccessKeyID: "id" + strconv.Itoa(int(index)), SecretAccessKey: "secret", SessionToken: fmt.Sprint(index), Expires: expires})
	}))
	defer sts.Close()
	provider := &rpcMeta{endpoint: sts.URL + "/mount/v1/test/", id: "session/", token: "volume-token", client: sts.Client()}
	cache := provider.S3CredentialsForShard(2)
	var reads atomic.Int32
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := reads.Add(1)
		expected := "2"
		if call == 1 {
			expected = "1"
		}
		if r.Header.Get("X-Amz-Security-Token") != expected {
			t.Errorf("S3 request %d used incorrect STS token", call)
		}
		w.Header().Set("Content-Length", "12")
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
	}))
	defer storage.Close()
	blob, err := object.NewS3WithProvider(kind, storage.URL+"/bucket", cache)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := blob.Head(context.Background(), "test/chunk"); err != nil {
			t.Fatal(err)
		}
	}
	if issues.Load() != 2 {
		t.Errorf("expected two STS calls, got %d", issues.Load())
	}
}
