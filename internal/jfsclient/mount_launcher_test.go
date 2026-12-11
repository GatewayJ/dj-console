package jfsclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestLauncherRestrictsWorkerSocket(t *testing.T) {
	dir := t.TempDir()
	base := "m-" + rand.Text()
	valid := filepath.Join(dir, base)
	var launched int
	handler := launcherHandler(dir, func(ctx context.Context, bootstrap []byte) error {
		launched++
		return nil
	})
	for _, tc := range []struct {
		socket, key string
		status      int
	}{
		{valid, "key", http.StatusCreated},
		{filepath.Join(filepath.Dir(dir), base), "key", http.StatusBadRequest},
		{dir + "/../" + filepath.Base(dir) + "/" + base, "key", http.StatusBadRequest},
		{filepath.Join(dir, "launcher.sock"), "key", http.StatusBadRequest},
		{valid, "", http.StatusBadRequest},
	} {
		data, err := json.Marshal(workerInit{WorkerKey: tc.key, Socket: tc.socket})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/workers", bytes.NewReader(data)))
		if w.Code != tc.status {
			t.Errorf("%s: got %d, want %d", tc.socket, w.Code, tc.status)
		}
	}
	if launched != 1 {
		t.Errorf("launched %d workers", launched)
	}
}
