package jfsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"time"

	"juicefs-console/juicefs/_overlay/pkg/djfsmonitor"
)

type MetadataSnapshot = djfsmonitor.Snapshot
type MetadataPool = djfsmonitor.Pool
type MetadataOperation = djfsmonitor.Operation
type MetadataSession = djfsmonitor.Session

func MetadataSessionRef(workerKey string) string {
	return djfsmonitor.SessionRef(workerKey)
}

var ErrMetadataOffline = errors.New("metadata server is offline")

// Snapshot bypasses the automatic launcher. Viewing an idle installation
// must neither start a Metadata Server nor prolong its idle timeout.
func (m *MetadataClient) Snapshot(ctx context.Context) (MetadataSnapshot, error) {
	return m.SnapshotView(ctx, nil)
}

func (m *MetadataClient) SnapshotView(ctx context.Context, query url.Values) (MetadataSnapshot, error) {
	if m == nil || m.Socket == "" {
		return MetadataSnapshot{}, ErrMetadataOffline
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", m.Socket)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://metadata/snapshot", nil)
	if err != nil {
		return MetadataSnapshot{}, err
	}
	req.URL.RawQuery = query.Encode()
	res, err := transport.RoundTrip(req)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return MetadataSnapshot{}, ErrMetadataOffline
		}
		return MetadataSnapshot{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return MetadataSnapshot{}, fmt.Errorf("metadata snapshot returned HTTP %d", res.StatusCode)
	}
	var snapshot MetadataSnapshot
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&snapshot); err != nil {
		return MetadataSnapshot{}, err
	}
	if snapshot.StartedAt.IsZero() || snapshot.Version == "" {
		return MetadataSnapshot{}, errors.New("incomplete metadata snapshot")
	}
	return snapshot, nil
}
