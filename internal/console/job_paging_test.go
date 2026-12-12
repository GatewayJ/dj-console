package console

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestJobCursorFollowsMatchingHistory(t *testing.T) {
	s := server{}
	for i := range 101 {
		id := fmt.Sprintf("job-%03d", i)
		s.jobList = append(s.jobList, job{ID: id, Volume: "east", Action: "backup"},
			job{ID: id + "-other", Volume: "west", Action: "backup"},
			job{ID: id + "-mkdir", Volume: "east", Action: "mkdir"})
	}
	read := func(before string) ([]job, string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.jobs(w, httptest.NewRequest("GET", "/api/jobs?volume=east&group=backups&before="+before, nil))
		var rows []job
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows, w.Header().Get("X-Next-Cursor")
	}
	page, cursor := read("")
	if len(page) != 100 || cursor != "job-001" || page[99].ID != cursor {
		t.Fatalf("unexpected first page: size=%d cursor=%q", len(page), cursor)
	}
	last, next := read(cursor)
	if len(last) != 1 || last[0].ID != "job-000" || next != "" {
		t.Fatalf("unexpected last page: %+v cursor=%q", last, next)
	}
	s.jobList = s.jobList[3:]
	page, cursor = read("")
	if len(page) != 100 || cursor != "" {
		t.Fatalf("unexpected cursor after exactly one full page: size=%d cursor=%q", len(page), cursor)
	}
}

func TestJSONBackupStorageUsesSavedHeader(t *testing.T) {
	const id = "ABCDABCDABCDABCDABCDABCDAB"
	s := server{dir: t.TempDir()}
	if _, err := s.readBackupSetting(id); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing backup returned %v", err)
	}
	write := func(body string) {
		t.Helper()
		f, err := os.Create(filepath.Join(s.dir, id+".json.gz"))
		if err != nil {
			t.Fatal(err)
		}
		gz := gzip.NewWriter(f)
		if _, err := io.WriteString(gz, body); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"Setting":{"Name":"vol","Storage":"minio","UUID":"uuid"},"FSTree":{}}`)
	cfg, err := s.readBackupSetting(id)
	if err != nil || cfg.Storage != "minio" || cfg.Name != "vol" {
		t.Fatalf("saved storage %q: %v", cfg.Storage, err)
	}
	write(`{"FSTree":{}}`)
	if _, err := s.readBackupSetting(id); err == nil {
		t.Fatal("missing configuration accepted")
	}
}
