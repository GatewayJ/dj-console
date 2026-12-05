package console

import (
	"crypto/sha256"
	"net/http"
)

func (s *server) registerSessions(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name, Password string }
		if !body(w, r, &q) {
			return
		}
		key, ok := s.login(q.Name, q.Password)
		if !ok {
			problem(w, 401, "账号或密码无效")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "jfs_session", Value: key, Path: "/", HttpOnly: true, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", SameSite: http.SameSiteStrictMode, MaxAge: 8 * 3600})
		respond(w, 200, true)
	})
	mux.HandleFunc("POST /api/logout", s.require(func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Cookie("jfs_session")
		s.mu.Lock()
		delete(s.sessions, sha256.Sum256([]byte(c.Value)))
		s.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "jfs_session", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
		respond(w, 200, true)
	}))
	mux.HandleFunc("GET /api/me", s.require(func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]string{"Name": s.admin}) }))
}
