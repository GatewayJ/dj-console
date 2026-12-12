package metrics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsScopedToVolume(t *testing.T) {
	t.Setenv("JFS_CONSOLE_PROMETHEUS_TOKEN", "example-credential")
	var sampledAt string
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("query"), `{vol_name="test-volume"}[5m]`) || r.Header.Get("Authorization") != "Bearer example-credential" {
			t.Error("invalid metric scope or credential")
		}
		queryTime := r.URL.Query().Get("time")
		if count > 0 && queryTime != sampledAt {
			t.Error("client metrics used different query times")
		}
		sampledAt = queryTime
		count++
		value := "12.5"
		if count == 2 {
			value = "NaN"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"result": []any{map[string]any{"value": []any{1, value}}}}})
	}))
	defer srv.Close()
	got, err := Snapshot(t.Context(), srv.URL, "test-volume")
	if err != nil {
		t.Fatal(err)
	}
	if got.SampledAt.IsZero() || sampledAt != got.SampledAt.Format(time.RFC3339Nano) || count != 4 || !got.Enabled || got.Values["read"] != nil || *got.Values["ops"] != 12.5 {
		t.Fatalf("invalid metrics: %+v", got)
	}
}
