package console

import (
	"encoding/json"
	"slices"
	"testing"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
)

func TestCreateFormatOptions(t *testing.T) {
	s := server{createDefaults: deployment.Defaults{MetaURL: "postgres://owner@db.example/data", Endpoints: []deployment.StorageEndpoint{{Endpoint: "https://s3.example", AccessKey: "test", SecretKey: "secret"}}}}
	var in externalInput
	err := json.Unmarshal([]byte(`{"Mode":"format","Name":"sample","FormatOptions":{"Capacity":5,"Inodes":100000,"TrashDays":0,"EnableACL":true,"Compression":"zstd","BlockSizeKiB":1024}}`), &in)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := s.prepareConnection(in)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var saved filesystem.Profile
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	want := []string{"--capacity", "5", "--inodes", "100000", "--trash-days", "0", "--enable-acl", "--compress", "zstd", "--block-size", "1024"}
	if got := saved.FormatOptions.Args(); !slices.Equal(got, want) {
		t.Fatalf("format arguments = %v, want %v", got, want)
	}
	p.FormatOptions.Capacity++
	if _, err := s.resumeFormatLocked(&p, saved, ""); err == nil {
		t.Fatal("accepted a retry with a different quota")
	}
	in.Mode = "attach"
	if _, _, err := s.prepareConnection(in); err == nil {
		t.Fatal("accepted format options on attach")
	}
}

func TestFormatOptionsValidation(t *testing.T) {
	days := uint64(36501)
	for _, opts := range []filesystem.FormatOptions{
		{Capacity: 1<<32 + 1}, {Inodes: 1<<60 + 1}, {TrashDays: &days},
		{BlockSizeKiB: 63}, {BlockSizeKiB: 3000}, {BlockSizeKiB: 32768}, {Compression: "unknown"},
	} {
		if opts.Validate() == nil {
			t.Errorf("invalid format options accepted: %+v", opts)
		}
	}
	if args := (filesystem.FormatOptions{}).Args(); len(args) != 0 {
		t.Errorf("empty options changed CLI defaults: %v", args)
	}
}
