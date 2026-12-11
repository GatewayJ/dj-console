package deployment

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestMountStorageLayouts(t *testing.T) {
	d := Defaults{Endpoints: []StorageEndpoint{
		{Endpoint: "https://store.example", ClientEndpoint: "https://files.example"},
		{Endpoint: "https://s3.eu-west-1.amazonaws.com"},
	}}
	for _, tc := range []struct {
		addr    string
		shards  int
		client  string
		buckets []string
	}{
		{"https://store.example/team/", 0, "https://files.example/team", []string{"team"}},
		{"https://team.store.example", 1, "https://files.example/team", []string{"team"}},
		{"https://shared.logs.s3.eu-west-1.amazonaws.com", 0, "https://shared.logs.s3.eu-west-1.amazonaws.com", []string{"shared.logs"}},
		{"https://store.example/team-%02d?disable-100-continue=true", 3, "https://files.example/team-%02d?disable-100-continue=true", []string{"team-00", "team-01", "team-02"}},
		{"https://team-%d.store.example", 2, "https://files.example/team-%d", []string{"team-0", "team-1"}},
	} {
		binding, err := d.MountStorage("s3", tc.addr, tc.shards)
		if err != nil || binding.ClientBucket != tc.client || !reflect.DeepEqual(binding.Buckets, tc.buckets) {
			t.Errorf("%s: got %+v, err %v", tc.addr, binding, err)
		}
	}
	for _, tc := range []struct {
		addr string
		n    int
	}{
		{"https://store.example//team", 1}, {"https://store.example/constant", 2}, {"https://store.example/a%2Fb", 1}, {"https://u:p@store.example/team", 1},
		{"https://team.store.example.other.example", 1}, {"https://unknown.example/team", 1},
		{"https://store.example/team?sig=private", 1}, {"https://store.example/team-%d", 257},
	} {
		if _, err := d.MountStorage("s3", tc.addr, tc.n); err == nil {
			t.Errorf("accepted invalid S3 binding %s", strings.Split(tc.addr, "?")[0])
		}
	}
}

func TestScopedShardSelection(t *testing.T) {
	binding := MountStorage{Buckets: []string{"team-0", "team-1"}}
	bucket, err := binding.ShardBucket(url.Values{"shard": {"1"}})
	if err != nil || bucket != "team-1" {
		t.Fatal(bucket, err)
	}
	for _, q := range []url.Values{nil, {"shard": {"0", "1"}}, {"shard": {"-1"}}, {"shard": {"2"}}, {"shard": {"other-bucket"}}} {
		if _, err := binding.ShardBucket(q); err == nil {
			t.Fatalf("accepted invalid shard selector %v", q)
		}
	}
}

func TestNativeMinioMountStorage(t *testing.T) {
	d := Defaults{Endpoints: []StorageEndpoint{{Endpoint: "http://server:9000", ClientEndpoint: "https://files.example"}}}
	for _, tc := range []struct {
		address string
		shards  int
		client  string
		buckets []string
		region  string
	}{
		{"server:9000/bucket", 0, "https://files.example/bucket", []string{"bucket"}, ""},
		{"http://server:9000/minio/my-bucket/unused?region=eu-west-1", 1, "https://files.example/my-bucket?region=eu-west-1", []string{"my-bucket"}, "eu-west-1"},
		{"http://server:9000/minio/team-%02d?region=eu-west-1", 2, "https://files.example/team-%02d?region=eu-west-1", []string{"team-00", "team-01"}, "eu-west-1"},
	} {
		binding, err := d.MountStorage("minio", tc.address, tc.shards)
		if err != nil || binding.ClientBucket != tc.client || binding.Region != tc.region || !reflect.DeepEqual(binding.Buckets, tc.buckets) {
			t.Errorf("%s: got %+v, err %v", tc.address, binding, err)
		}
	}
	for _, address := range []string{"http://server:9000/minio/", "http://server:9000", "http://server:9000/team?region=//other.host", "http://team.server:9000"} {
		if _, err := d.MountStorage("minio", address, 1); err == nil {
			t.Errorf("accepted invalid MinIO mount %q", address)
		}
	}
}

func TestMountIssuerPublicAddresses(t *testing.T) {
	d := Defaults{Endpoints: []StorageEndpoint{
		{Endpoint: "http://minio:9000", ClientEndpoint: "https://objects.example"},
		{Endpoint: "https://s3.eu-west-1.amazonaws.com"},
	}}
	for _, tc := range []struct {
		address        string
		shards         int
		issuer, client string
		buckets        []string
	}{
		{"https://objects.example:443/bucket/suffix", 0, "http://minio:9000", "https://objects.example/bucket", []string{"bucket"}},
		{"https://team-%02d.objects.example", 2, "http://minio:9000", "https://objects.example/team-%02d", []string{"team-00", "team-01"}},
		{"bucket", 0, "https://s3.eu-west-1.amazonaws.com", "bucket", []string{"bucket"}},
		{"bucket-%02d", 2, "https://s3.eu-west-1.amazonaws.com", "bucket-%02d", []string{"bucket-00", "bucket-01"}},
	} {
		binding, err := d.MountStorage("s3", tc.address, tc.shards)
		if err != nil || binding.Endpoint != tc.issuer || binding.ClientBucket != tc.client || !reflect.DeepEqual(binding.Buckets, tc.buckets) {
			t.Errorf("%s: got %+v, err %v", tc.address, binding, err)
		}
	}
	d.Endpoints = append(d.Endpoints, StorageEndpoint{Endpoint: "https://s3.us-east-1.amazonaws.com", ClientEndpoint: "https://objects.example"})
	for _, ambiguous := range []string{"bucket", "https://objects.example/team"} {
		if _, err := d.MountStorage("s3", ambiguous, 0); err == nil {
			t.Fatal("accepted ambiguous S3 issuer", ambiguous)
		}
	}
}
