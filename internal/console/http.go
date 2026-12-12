package console

import (
	"crypto/sha256"
	_ "embed"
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
func (s *server) authenticatedLocked(r *http.Request) bool {
	c, err := r.Cookie("jfs_session")
	return err == nil && s.sessions[sha256.Sum256([]byte(c.Value))].After(time.Now())
}

func (s *server) require(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		authenticated := s.authenticatedLocked(r)
		s.mu.Unlock()
		if !authenticated {
			problem(w, 401, "请登录管理控制台")
			return
		}
		h(w, r)
	}
}

//go:embed openapi.json
var openAPI []byte

type routeRegistrar interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}

func (s *server) registerAPI(mux routeRegistrar) {
	s.registerDeployment(mux)
	s.registerSessions(mux)
	s.registerVolumes(mux)
	s.registerJobs(mux)
	s.registerMonitoring(mux)
}
func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	s.registerAPI(mux)
	static := http.FileServerFS(web.Files())
	root := http.NewServeMux()
	root.Handle("GET /", static)
	root.HandleFunc("POST /mount/v1/{name}/open", s.mountHTTP)
	root.HandleFunc("POST /mount/v1/{name}/{id}/{op}", s.mountHTTP)
	root.HandleFunc("GET /swagger/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(openAPI)
	})
	api := s.apiHandler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			api.ServeHTTP(w, r)
			return
		}
		root.ServeHTTP(w, r)
	})
}

func (s *server) apiHandler(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h, pattern := mux.Handler(r)
		if pattern == "" {
			// Preserve the Allow header selected by ServeMux.
			h.ServeHTTP(jsonRouteError{w}, r)
			return
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodDelete:
			if origin := r.Header.Get("Origin"); origin != "" {
				p, err := url.Parse(origin)
				if err != nil || p.Host != r.Host {
					problem(w, 403, "来源地址无效")
					return
				}
			}
			isUpload := pattern == "POST /api/volumes/{name}/files" && r.Header.Get("X-JuiceFS-Upload") == "1" && r.Header.Get("Content-Type") == "application/octet-stream"
			if r.Method != http.MethodDelete && !isUpload && strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
				problem(w, 415, "需要 JSON 请求")
				return
			}
		}
		switch pattern {
		case "GET /api/client-binary", "GET /api/client-binary/info", "GET /api/volumes/{name}/files", "POST /api/volumes/{name}/files":
			// Transfers capture their volume identity before SDK I/O.
		case "PUT /api/config", "POST /api/config/reload", "POST /api/volumes/{name}/mount-token/rotate", "POST /api/volumes/{name}/mount-token/revoke":
			s.configGate.Lock()
			defer s.configGate.Unlock()
		default:
			s.configGate.RLock()
			defer s.configGate.RUnlock()
		}
		mux.ServeHTTP(w, r)
	})
}

type jsonRouteError struct{ http.ResponseWriter }

func (w jsonRouteError) WriteHeader(status int) {
	problem(w.ResponseWriter, status, http.StatusText(status))
}
func (w jsonRouteError) Write(b []byte) (int, error) { return len(b), nil }
