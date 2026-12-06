package console

import "net/http"

func jobReference(w http.ResponseWriter, status int, id string) {
	w.Header().Set("Location", "/api/jobs/"+id)
	respond(w, status, map[string]string{"id": id})
}

func (s *server) registerJobs(mux routeRegistrar) {
	mux.HandleFunc("GET /api/jobs", s.require(s.jobs))
	mux.HandleFunc("GET /api/jobs/{id}", s.require(func(w http.ResponseWriter, r *http.Request) {
		j, ok := s.findJob(r.PathValue("id"))
		if !ok {
			problem(w, 404, "任务不存在")
			return
		}
		respond(w, 200, j)
	}))
	mux.HandleFunc("GET /api/jobs/{id}/artifact", s.require(s.jobArtifact))
}

func (s *server) jobArtifact(w http.ResponseWriter, r *http.Request) {
	j, ok := s.findJob(r.PathValue("id"))
	if ok && j.State == "succeeded" {
		switch j.Action {
		case "backup":
			s.serveArtifact(w, r, j.ID, j.Volume+"-metadata", ".bin", ".json.gz")
			return
		case "debug":
			s.serveArtifact(w, r, j.ID, "juicefs-debug", ".zip")
			return
		}
	}
	problem(w, 404, "任务文件不存在")
}
