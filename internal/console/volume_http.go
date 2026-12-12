package console

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/metrics"
)

func (s *server) inspect(w http.ResponseWriter, r *http.Request, op string) {
	p, e := s.lookup(r.PathValue("name"))
	if errors.Is(e, os.ErrNotExist) {
		problem(w, 404, "卷不存在")
		return
	}
	if e != nil {
		problem(w, 503, e.Error())
		return
	}
	q := r.URL.Query()
	req := jfsclient.Request{Operation: op, Path: q.Get("path")}
	if req.Path == "" {
		req.Path = "/"
	}
	switch op {
	case "features":
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		setting, err := s.runtime.MetadataSetting(ctx, p)
		if err != nil || setting.Name != p.Name {
			problem(w, 422, "无法读取当前卷的功能配置")
			return
		}
		respond(w, 200, setting.VolumeFeatures)
		return
	case "services":
		respond(w, 200, s.services.List(p.Name))
		return
	case "connection":
		host, _ := os.Hostname()
		s.mu.Lock()
		pending := s.records.Destroys[p.Name]
		s.mu.Unlock()
		respond(w, 200, map[string]any{"pendingDestroyUUID": pending.UUID, "localMount": p.LocalMount, "host": host, "meta": p.MetaURL, "bucket": p.Bucket, "canEdit": s.profiles[p.Name].Name == "" && !p.Independent && !p.ScopedS3, "canFormat": p.Storage != "", "canRestore": os.Geteuid() == 0, "canBenchBucket": p.Storage == "s3" && p.Bucket != "" && !p.ScopedS3})
		return
	case "performance":
		perf, err := metrics.Snapshot(r.Context(), s.prometheus, p.Name)
		if err != nil {
			problem(w, 502, err.Error())
			return
		}
		respond(w, 200, perf)
		return
	case "history":
		s.mu.Lock()
		points := s.samples[p.Name]
		s.mu.Unlock()
		if points == nil {
			points = [][4]int64{}
		}
		respond(w, 200, points)
		return
	case "trash-status":
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		stats, err := s.runtime.TrashStatus(ctx, p)
		if err != nil {
			problem(w, 422, "回收站统计读取失败："+err.Error())
			return
		}
		respond(w, 200, stats)
		return
	case "status", "quotas":
	case "session":
		req.SID, e = strconv.ParseUint(q.Get("sid"), 10, 64)
		if e != nil || req.SID == 0 {
			problem(w, 400, "会话编号无效")
			return
		}
	case "browse", "summary", "acl":
		req.Kind = q.Get("kind")
		if op == "acl" && req.Kind != "access" && req.Kind != "default" {
			problem(w, 400, "ACL 类型无效")
			return
		}
		if !validPath(req.Path) {
			problem(w, 400, "卷内路径无效")
			return
		}
		if off := q.Get("offset"); off != "" {
			req.Offset, e = strconv.Atoi(off)
			if e != nil || req.Offset < 0 || req.Offset > 1000000 {
				problem(w, 400, "分页位置无效")
				return
			}
		}
	default:
		problem(w, 404, "页面不存在")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	b, e := s.runtime.SDK(ctx, p, req)
	if e != nil {
		problem(w, 422, e.Error())
		return
	}
	if op == "status" {
		s.sample(p, b)
	}
	respond(w, 200, b)
}
func (s *server) jobs(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("volume")
	group := r.URL.Query().Get("group")
	before := r.URL.Query().Get("before")
	switch group {
	case "", "latest", "previous-scan", "backups", "changes":
	default:
		problem(w, 400, "任务分组无效")
		return
	}
	if (group == "latest" || group == "previous-scan") && filter == "" {
		problem(w, 400, "请选择文件系统")
		return
	}
	seen := make(map[string]bool)
	out := []job{}
	s.mu.Lock()
	for i := len(s.jobList) - 1; i >= 0; i-- {
		j := s.jobList[i]
		if before != "" {
			if before == j.ID {
				before = ""
			}
			continue
		}
		if group == "backups" && j.Action != "backup" && j.Action != "recover" && j.Action != "verify-backup" {
			continue
		}
		if group == "changes" && j.Action != "enable-changelog" && j.Action != "disable-changelog" && j.Action != "changelog" {
			continue
		}
		if filter != "" && j.Volume != filter {
			continue
		}
		if group == "previous-scan" {
			if j.Action == "gc" && j.State == "succeeded" {
				out = append(out, j)
				break
			}
			continue
		}
		if group == "latest" {
			if seen[j.Action] {
				continue
			}
			seen[j.Action] = true
		} else if len(out) == 100 {
			w.Header().Set("X-Next-Cursor", out[len(out)-1].ID)
			break
		}
		out = append(out, j)
	}
	s.mu.Unlock()
	respond(w, 200, out)
}

func (s *server) fileQuery(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Op, Path string
		Options  jfsclient.FileOptions
	}
	if !body(w, r, &q) {
		return
	}
	if !jfsclient.IsFileQuery(q.Op) {
		problem(w, 400, "请选择查询操作")
		return
	}
	if err := jfsclient.ValidateFileOptions(q.Op, q.Path, q.Options); err != nil {
		problem(w, 400, err.Error())
		return
	}
	p, err := s.lookup(r.PathValue("name"))
	if errors.Is(err, os.ErrNotExist) {
		problem(w, 404, "卷不存在")
		return
	}
	if err != nil {
		problem(w, 503, "无法读取卷连接")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	raw, err := s.runtime.SDK(ctx, p, jfsclient.Request{Operation: q.Op, Path: q.Path, Options: q.Options})
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	respond(w, 200, raw)
}
