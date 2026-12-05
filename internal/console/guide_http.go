package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"juicefs-console/internal/jfsclient"
)

func (s *server) mountGuide(w http.ResponseWriter, r *http.Request) {
	p, err := s.lookup(r.PathValue("name"))
	if errors.Is(err, os.ErrNotExist) {
		problem(w, 404, "卷不存在")
		return
	}
	if err != nil {
		problem(w, 503, "无法读取卷连接")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	raw, err := s.runtime.SDK(ctx, p, jfsclient.Request{Operation: "guide-storage"})
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	var storage jfsclient.Storage
	if json.Unmarshal(raw, &storage) != nil {
		problem(w, 502, "无法读取卷的对象存储地址")
		return
	}
	g := makeGuide(p, storage, s.runtime.CLI, s.createDefaults)
	g.CanEdit = s.profiles[p.Name].Name == "" && !p.Independent && !p.ScopedS3
	respond(w, 200, g)
}
