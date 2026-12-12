package console

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func (s *server) transferProfile(r *http.Request, upload bool) (filesystem.Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.authenticatedLocked(r) {
		return filesystem.Profile{}, os.ErrPermission
	}
	p, err := s.lookupLocked(r.PathValue("name"))
	if err == nil && upload {
		return s.ownerProfile(p)
	}
	return p, err
}

func (s *server) transferFile(w http.ResponseWriter, r *http.Request) {
	upload := r.Method == http.MethodPost
	p, err := s.transferProfile(r, upload)
	if errors.Is(err, os.ErrPermission) {
		problem(w, 401, "请登录管理控制台")
		return
	}
	if errors.Is(err, os.ErrNotExist) {
		problem(w, 404, "卷不存在")
		return
	}
	if err != nil {
		problem(w, 500, "读取卷配置失败")
		return
	}
	target := r.URL.Query().Get("path")
	if !validPath(target) || target == "/" {
		problem(w, 400, "请输入文件绝对路径")
		return
	}
	req := jfsclient.Request{Path: target, Operation: "download"}
	if upload && (r.Header.Get("X-JuiceFS-Upload") != "1" || r.Header.Get("Content-Type") != "application/octet-stream") {
		problem(w, 415, "请上传文件内容")
		return
	}
	select {
	case s.transfers <- struct{}{}:
		defer func() { <-s.transfers }()
	default:
		problem(w, 429, "文件传输繁忙，请稍后重试")
		return
	}
	f, err := os.CreateTemp(s.dir, "transfer-*")
	if err != nil {
		problem(w, 500, "无法创建临时文件")
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	req.TransferFile = f.Name()
	if upload {
		// Transfers may outlive the normal JSON request deadline.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Hour))
		req.Operation = "upload"
		req.Overwrite = r.URL.Query().Get("overwrite") == "true"
		if _, err = io.Copy(f, r.Body); err != nil {
			problem(w, 400, "文件上传中断")
			return
		}
		current, err := s.transferProfile(r, true)
		if errors.Is(err, os.ErrPermission) {
			problem(w, 401, "请登录管理控制台")
			return
		}
		if err != nil || !current.Equal(p) {
			problem(w, 409, "文件传输期间卷连接已变更")
			return
		}
	}
	if _, err = s.runtime.SDK(r.Context(), p, req); err != nil {
		problem(w, 422, err.Error())
		return
	}
	if upload {
		respond(w, 201, true)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(target)}))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, path.Base(target), time.Time{}, f)
}
