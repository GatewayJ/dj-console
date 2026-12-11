package jfsclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestMetadataSnapshotDoesNotLaunchServer(t *testing.T) {
	dir := t.TempDir()
	client := NewMetadataClient(dir, "/missing/juicefs", 12, false)
	defer client.Close()
	if _, err := client.Snapshot(t.Context()); !errors.Is(err, ErrMetadataOffline) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("snapshot created files %v, %v", entries, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Snapshot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation returned %v", err)
	}
}

func TestMetadataSnapshotPrivateTransport(t *testing.T) {
	client := NewMetadataClient(t.TempDir(), "/missing/juicefs", 12, false)
	defer client.Close()
	listener, err := net.Listen("unix", client.Socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/snapshot" || r.Method != "GET" || r.Header.Get("X-Djfs-Worker-Key") != "" {
			t.Errorf("unexpected metadata query %v", r)
		}
		json.NewEncoder(w).Encode(MetadataSnapshot{
			Version: "1.4.2", StartedAt: time.Now(), Pools: []MetadataPool{{ID: 1, Limit: 12}},
			Sessions: []MetadataSession{{Ref: MetadataSessionRef("sample-key"), Volume: "data", SID: 7}},
		})
	})}
	defer srv.Close()
	go srv.Serve(listener)
	snap, err := client.Snapshot(t.Context())
	if err != nil || len(snap.Pools) != 1 || snap.Pools[0].Limit != 12 || len(snap.Sessions) != 1 || snap.Sessions[0].SID != 7 || len(snap.Sessions[0].Ref) != 32 {
		t.Fatalf("invalid snapshot %#v, %v", snap, err)
	}
}
