package metrics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsScopedToVolume(t *testing.T) {
	t.Setenv("JFS_CONSOLE_PROMETHEUS_TOKEN", "example-credential")
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("query"), `{vol_name="test-volume"}[5m]`) || r.Header.Get("Authorization") != "Bearer example-credential" {
			t.Error("invalid metric scope or credential")
		}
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
	if count != 4 || !got.Enabled || got.Values["read"] != nil || *got.Values["ops"] != 12.5 {
		t.Fatalf("invalid metrics: %+v", got)
	}
}
