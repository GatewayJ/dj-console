package console

import (
	"net/http"
)

func (s *server) registerJobs(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/jobs", s.require(s.jobs))
	mux.HandleFunc("GET /api/backup/{id}", s.require(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		vol := s.completedJobVolume(id, "backup")
		if vol == "" {
			problem(w, 404, "备份不存在")
			return
		}
		s.serveArtifact(w, r, id, vol+"-metadata", ".bin", ".json.gz")
	}))
	mux.HandleFunc("GET /api/diagnostics/{id}", s.require(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if s.completedJobVolume(id, "debug") == "" {
			problem(w, 404, "诊断包不存在")
			return
		}
		s.serveArtifact(w, r, id, "juicefs-debug", ".zip")
	}))
}
