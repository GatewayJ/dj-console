package console

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"juicefs-console/internal/jsonutil"
	"juicefs-console/web"
)

func respond(w http.ResponseWriter, status int, x any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(x)
}
func problem(w http.ResponseWriter, status int, text string) {
	respond(w, status, map[string]string{"error": text})
}
func body(w http.ResponseWriter, r *http.Request, v any) bool {
	if e := jsonutil.Decode(http.MaxBytesReader(w, r.Body, 16384), v); e != nil {
		problem(w, 400, e.Error())
		return false
	}
	return true
}
func (s *server) require(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, e := r.Cookie("jfs_session")
		var expiry time.Time
		if e == nil {
			s.mu.Lock()
			expiry = s.sessions[sha256.Sum256([]byte(c.Value))]
			s.mu.Unlock()
		}
		if !expiry.After(time.Now()) {
			problem(w, 401, "请登录管理控制台")
			return
		}
		h(w, r)
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	s.registerDeployment(mux)
	s.registerSessions(mux)
	s.registerVolumes(mux)
	s.registerJobs(mux)
	mux.Handle("GET /", http.FileServerFS(web.Files()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		if r.Method == "POST" {
			origin := r.Header.Get("Origin")
			if origin != "" {
				p, e := url.Parse(origin)
				if e != nil || p.Host != r.Host {
					problem(w, 403, "来源地址无效")
					return
				}
			}
			isUpload := strings.HasSuffix(r.URL.Path, "/files") && r.Header.Get("X-JuiceFS-Upload") == "1" && r.Header.Get("Content-Type") == "application/octet-stream"
			if !isUpload && strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
				problem(w, 415, "需要 JSON 请求")
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method == "POST" && (r.URL.Path == "/api/config" || r.URL.Path == "/api/config/reload") {
				s.configGate.Lock()
				defer s.configGate.Unlock()
			} else {
				s.configGate.RLock()
				defer s.configGate.RUnlock()
			}
		}
		mux.ServeHTTP(w, r)
	})
}
