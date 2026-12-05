package console

import (
	"errors"
	"net/http"
	"os"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/jsonutil"
)

func (s *server) showConfig(w http.ResponseWriter, r *http.Request) {
	raw, err := os.ReadFile(s.configPath)
	if err != nil {
		problem(w, 500, "无法读取当前配置文件")
		return
	}
	respond(w, 200, map[string]any{"path": s.configPath, "text": string(raw), "revision": deployment.Revision(raw), "activeRevision": s.activeRevision, "catalog": s.stateConfig.Schema + "." + s.stateConfig.Table})
}

func (s *server) applyConfig(w http.ResponseWriter, r *http.Request) {
	write := r.URL.Path == "/api/config"
	var request struct {
		Revision string
		Text     *string
	}
	if err := jsonutil.Decode(http.MaxBytesReader(w, r.Body, 1<<20), &request); err != nil {
		problem(w, 400, err.Error())
		return
	}
	raw, err := os.ReadFile(s.configPath)
	if err != nil {
		problem(w, 500, "无法读取配置文件")
		return
	}
	if write {
		if request.Text == nil {
			problem(w, 400, "请提交配置内容")
			return
		}
		if request.Revision != deployment.Revision(raw) {
			problem(w, 409, "磁盘配置已更新，请读取最新版本后再保存")
			return
		}
		raw = []byte(*request.Text)
	}
	reauth, err := s.reloadDeployment(r.Context(), raw, request.Revision, write)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, errConfigBusy), errors.Is(err, errConfigChanged):
			status = http.StatusConflict
		case errors.Is(err, errConfigWrite):
			status = http.StatusInternalServerError
		}
		problem(w, status, err.Error())
		return
	}
	respond(w, 200, map[string]any{"revision": s.activeRevision, "reauth": reauth})
}
