package console

import (
	"crypto/sha256"
	"net/http"
)

func (s *server) registerSessions(mux routeRegistrar) {
	mux.HandleFunc("POST /api/session", s.createSession)
	mux.HandleFunc("GET /api/session", s.require(s.currentSession))
	mux.HandleFunc("DELETE /api/session", s.require(s.endSession))
}

func (s *server) createSession(w http.ResponseWriter, r *http.Request) {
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
	s.currentSession(w, r)
}
func (s *server) endSession(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Cookie("jfs_session")
	s.mu.Lock()
	delete(s.sessions, sha256.Sum256([]byte(c.Value)))
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "jfs_session", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	w.WriteHeader(http.StatusNoContent)
}
func (s *server) currentSession(w http.ResponseWriter, r *http.Request) {
	respond(w, 200, map[string]string{"Name": s.admin})
}
