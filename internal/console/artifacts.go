package console

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (s *server) saveArtifact(ctx context.Context, key, path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return s.store.Put(ctx, "backups/"+key, f)
}

// JuiceFS CLI requires seekable files. Materialize a private temporary copy for this operation.
func (s *server) artifact(ctx context.Context, id string, exts ...string) (string, error) {
	for _, ext := range exts {
		f, e := os.CreateTemp(s.dir, "artifact-*"+ext)
		if e != nil {
			return "", e
		}
		e = s.store.Get(ctx, "backups/"+id+ext, f)
		closeErr := f.Close()
		if e == nil && closeErr == nil {
			return f.Name(), nil
		}
		os.Remove(f.Name())
		if e == nil {
			return "", closeErr
		}
		if !errors.Is(e, os.ErrNotExist) {
			return "", e
		}
	}
	return "", os.ErrNotExist
}
func (s *server) serveArtifact(w http.ResponseWriter, r *http.Request, id, filename string, exts ...string) {
	path, e := s.artifact(r.Context(), id, exts...)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			problem(w, 404, "文件不存在")
		} else {
			problem(w, 503, "无法读取文件")
		}
		return
	}
	defer os.Remove(path)
	ext := filepath.Ext(path)
	if strings.HasSuffix(path, ".json.gz") {
		ext = ".json.gz"
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+ext+`"`)
	http.ServeFile(w, r, path)
}
