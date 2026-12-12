package console

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/juicefs/_overlay/pkg/djfsmonitor"
)

func TestMonitoringViews(t *testing.T) {
	client := jfsclient.NewMetadataClient(t.TempDir(), "", 8, true)
	defer client.Close()
	s := server{runtime: &jfsclient.Runner{Metadata: client}, profiles: map[string]filesystem.Profile{
		"alpha": {Name: "alpha", MetaURL: "postgres://local/db"},
	}}
	native := make([]djfsmonitor.Session, 1000)
	channels := make(map[string]djfsmonitor.Channel, len(native))
	for i := range native {
		ref := fmt.Sprintf("private-ref-%04d", i)
		s.mounts.sessions.Store(ref, &mountSession{setting: jfsclient.Setting{Name: "alpha"}, process: t.Context(), metrics: sessionMetrics{ref: ref}})
		native[i] = djfsmonitor.Session{Volume: "alpha", Ref: ref, SID: uint64(i + 1), DirectReads: 1, OpenFiles: i + 1}
		channels[ref] = djfsmonitor.Channel{Volume: "alpha", Reads: djfsmonitor.DirectChannel}
	}
	// A sample from another volume must never be attributed to this mount.
	native[0].Volume = "other"
	channels[native[0].Ref] = djfsmonitor.Channel{Volume: "other", Reads: djfsmonitor.DirectChannel}
	s.mounts.pending.Store("pending", mountRecord{Setting: jfsclient.Setting{Name: "alpha"}})
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				md := djfsmonitor.Snapshot{Version: "test", StartedAt: time.Unix(1, 0), Operations: []djfsmonitor.Operation{{Name: "GetAttr", Calls: 500}}}
				if legacy || q.Get("view") == "" {
					md.Sessions = native
				} else if q.Get("view") == "summary" {
					md.Channels = channels
				} else if q.Get("view") == "sessions" {
					for _, item := range native {
						if q.Has("volume") && item.Volume != q.Get("volume") {
							continue
						}
						if q.Has("sid") {
							md.LinkedRefs = append(md.LinkedRefs, item.Ref)
						}
						if slices.Contains(q["ref"], item.Ref) || slices.Contains(q["sid"], fmt.Sprint(item.SID)) {
							md.Sessions = append(md.Sessions, item)
						}
					}
				}
				_ = json.NewEncoder(w).Encode(md)
			})
			listener, err := net.Listen("unix", client.Socket)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: handler}
			go srv.Serve(listener)
			defer srv.Close()
			get := func(query string, dest any) int {
				t.Helper()
				w := httptest.NewRecorder()
				s.monitoring(w, httptest.NewRequest("GET", "/api/monitoring"+query, nil))
				if w.Code != 200 || strings.Contains(w.Body.String(), "private-ref-") {
					t.Fatalf("unexpected response for %s (HTTP %d)", query, w.Code)
				}
				if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
					t.Fatal(err)
				}
				return w.Body.Len()
			}
			var full, summary monitoringResponse
			fullBytes := get("", &full)
			summaryBytes := get("?view=summary", &summary)
			t.Logf("1000 active mounts plus one recovering: full=%d summary=%d bytes", fullBytes, summaryBytes)
			if len(full.Mounts.Sessions) != 1001 || len(summary.Mounts.Sessions) != 0 || summary.Mounts.VolumeCounts["alpha"] != (volumeMountCounts{Active: 1000, Recovering: 1}) ||
				summary.Mounts.ChannelCounts["direct"] != 999 || summary.Mounts.ChannelCounts["unknown"] != 1 || summary.Mounts.ChannelCounts["recovering"] != 1 ||
				summary.Status != "online" || summary.Metadata.Operations[0].Calls != 500 || summaryBytes*50 >= fullBytes {
				t.Fatalf("unexpected summary (%d bytes vs %d): %+v", summaryBytes, fullBytes, summary)
			}
			readPage := func(query string) monitorSessionPage {
				var page monitorSessionPage
				get("?view=sessions&"+query, &page)
				return page
			}
			page := readPage("limit=2&offset=50")
			if page.Total != 1001 || len(page.Sessions) != 2 || page.Sessions[0].Metadata.SID != full.Mounts.Sessions[50].Metadata.SID || page.Sessions[1].Metadata.OpenFiles != full.Mounts.Sessions[51].Metadata.OpenFiles {
				t.Fatal("unexpected page", page)
			}
			page = readPage("volume=alpha&sids=980,999")
			if page.Total != 2 || page.Unlinked != 2 || len(page.Sessions) != 2 || page.Sessions[0].Metadata.SID != 980 || page.Sessions[1].Metadata.OpenFiles != 999 {
				t.Fatal("unexpected filtered page", page)
			}
			page = readPage("state=recovery")
			if page.Total != 1 || len(page.Sessions) != 1 || page.Sessions[0].State != "recovering" {
				t.Fatal("unexpected recovery filter", page)
			}
			page = readPage("offset=1001")
			if page.Total != 1001 || len(page.Sessions) != 0 {
				t.Fatal("unexpected last page", page)
			}
		})
	}
	for _, query := range []string{"limit=101", "offset=-1", "state=invalid", "sids=2", "volume=alpha&sids=x"} {
		w := httptest.NewRecorder()
		s.monitoring(w, httptest.NewRequest("GET", "/api/monitoring?view=sessions&"+query, nil))
		if w.Code != 400 {
			t.Fatalf("%s status %d", query, w.Code)
		}
	}
}
