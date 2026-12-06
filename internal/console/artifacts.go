package console

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Artifacts live in the private directory of the current Console process.
func (s *server) artifact(id string, exts ...string) (string, error) {
	if !backupID.MatchString(id) {
		return "", os.ErrNotExist
	}
	for _, ext := range exts {
		path := filepath.Join(s.dir, id+ext)
		if _, err := os.Stat(path); err == nil {
			return path, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", os.ErrNotExist
}
func (s *server) serveArtifact(w http.ResponseWriter, r *http.Request, id, filename string, exts ...string) {
	path, e := s.artifact(id, exts...)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			problem(w, 404, "文件不存在")
		} else {
			problem(w, 503, "无法读取文件")
		}
		return
	}
	ext := filepath.Ext(path)
	if strings.HasSuffix(path, ".json.gz") {
		ext = ".json.gz"
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+ext+`"`)
	http.ServeFile(w, r, path)
}
