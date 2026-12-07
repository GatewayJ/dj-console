package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
)

func TestFormatUsesStoredEndpointAfterReordering(t *testing.T) {
	var seen []string
	storage := func(key string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/minio/admin/v3/info-service-account" || !strings.Contains(r.Header.Get("Authorization"), "Credential="+key+"/") {
				t.Error("unexpected bucket or signing identity")
			}
			seen = append(seen, key)
			w.WriteHeader(http.StatusForbidden)
		}))
	}
	west, east := storage("west"), storage("east")
	defer west.Close()
	defer east.Close()
	d := deployment.Defaults{MetaURL: "postgres://owner@localhost/db", Endpoints: []deployment.StorageEndpoint{
		{Endpoint: east.URL, AccessKey: "east", SecretKey: "secret"},
		{Endpoint: west.URL + "/", AccessKey: "west", SecretKey: "secret"},
	}}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	s := server{createDefaults: d}
	p := filesystem.Profile{Name: "team-alpha", Bucket: west.URL + "/team-alpha", ScopedS3: true, Auth: filesystem.Credentials{AccessKey: "testaccount", SecretKey: "testpassword"}}
	if _, err := s.execute(context.Background(), p, "job", action{Op: "format"}); err == nil || len(seen) != 1 || seen[0] != "west" {
		t.Fatal("expected the stored endpoint and its configured key")
	}
	s.createDefaults.Endpoints = s.createDefaults.Endpoints[:1]
	if _, err := s.execute(context.Background(), p, "job", action{Op: "format"}); err == nil || len(seen) != 1 {
		t.Fatal("removed endpoint redirected the operation")
	}
}

func TestEndpointValidation(t *testing.T) {
	for _, addresses := range [][]string{
		{}, {"https://a.example/bucket"}, {"https://user@a.example"},
		{"https://a.example?x=1"}, {"https://a.example#section"},
		{"https://A.example/", "https://a.example"},
	} {
		d := deployment.Defaults{MetaURL: "postgres://user@localhost/db"}
		for _, address := range addresses {
			d.Endpoints = append(d.Endpoints, deployment.StorageEndpoint{Endpoint: address, AccessKey: "ak", SecretKey: "secret"})
		}
		if err := d.Validate(); err == nil {
			t.Errorf("accepted invalid endpoint list %v", addresses)
		}
	}
}
