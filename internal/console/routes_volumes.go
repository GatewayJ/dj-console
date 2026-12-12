package console

import (
	"errors"
	"net/http"
	"os"

	"juicefs-console/internal/volumename"
)

func (s *server) registerVolumes(mux routeRegistrar) {
	mux.HandleFunc("GET /api/cli", s.require(func(w http.ResponseWriter, r *http.Request) {
		c, err := s.runtime.Commands(r.Context())
		if err != nil {
			problem(w, 502, err.Error())
			return
		}
		respond(w, 200, c)
	}))
	mux.HandleFunc("GET /api/cli/{command}", s.require(func(w http.ResponseWriter, r *http.Request) {
		h, err := s.runtime.CommandHelp(r.Context(), r.PathValue("command"))
		if err != nil {
			problem(w, 400, err.Error())
			return
		}
		respond(w, 200, h)
	}))
	mux.HandleFunc("GET /api/volumes", s.require(func(w http.ResponseWriter, r *http.Request) { respond(w, 200, s.listVolumes()) }))
	mux.HandleFunc("GET /api/volume-defaults", s.require(s.volumeDefaults))
	mux.HandleFunc("POST /api/mount-password-preview", s.require(s.passwordPreview))
	mux.HandleFunc("POST /api/volumes", s.require(s.registerVolume))
	mux.HandleFunc("PUT /api/volumes/{name}/connection", s.require(s.updateConnection))
	mux.HandleFunc("POST /api/volumes/{name}/file-query", s.require(s.fileQuery))
	for _, view := range []string{"features", "services", "connection", "performance", "history", "trash-status", "status", "quotas", "session", "browse", "summary", "acl"} {
		mux.HandleFunc("GET /api/volumes/{name}/"+view, s.require(func(w http.ResponseWriter, r *http.Request) { s.inspect(w, r, view) }))
	}
	mux.HandleFunc("POST /api/volumes/{name}/mount-token", s.require(s.issueMountToken))
	mux.HandleFunc("GET /api/volumes/{name}/mount-guide", s.require(s.mountGuide))
	mux.HandleFunc("POST /api/volumes/{name}/jobs", s.require(s.submitJob))
	mux.HandleFunc("POST /api/volumes/{name}/files", s.require(s.transferFile))
	mux.HandleFunc("GET /api/volumes/{name}/files", s.require(s.transferFile))
}

func (s *server) volumeDefaults(w http.ResponseWriter, r *http.Request) {
	p := s.createDefaults
	type option struct{ Name, Endpoint string }
	options := make([]option, 0, len(p.Endpoints))
	for _, e := range p.Endpoints {
		options = append(options, option{e.Name, e.Endpoint})
	}
	modes := []string{}
	if p.OffersIndependentAccounts() {
		modes = append(modes, accountIndependent)
	}
	if p.CanCreate() {
		modes = append(modes, accountShared)
	}
	respond(w, 200, map[string]any{"CanCreate": len(modes) > 0, "AccountModes": modes, "Endpoints": options, "NamePattern": volumename.Pattern, "NameRule": volumename.Rule, "ExistingNamePattern": volumename.ExistingPattern, "ExistingNameRule": volumename.ExistingRule})
}

func (s *server) passwordPreview(w http.ResponseWriter, r *http.Request) {
	var q struct{ Name string }
	if !body(w, r, &q) {
		return
	}
	password, ticket, err := s.previewMountPassword(q.Name)
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	respond(w, 200, map[string]string{"Password": password, "Ticket": ticket})
}

func (s *server) registerVolume(w http.ResponseWriter, r *http.Request) {
	var q externalInput
	if !body(w, r, &q) {
		return
	}
	if q.Mode != "attach" && q.Mode != "format" {
		problem(w, 400, "请选择创建或接入文件系统")
		return
	}
	s.saveConnection(w, r, q)
}

func (s *server) updateConnection(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Tenant, MetaURL, Password, Bucket, AccessKey, SecretKey string
		ClearPassword                                           bool
	}
	if !body(w, r, &q) {
		return
	}
	s.saveConnection(w, r, externalInput{Name: r.PathValue("name"), Mode: "update", ClearPassword: q.ClearPassword, Tenant: q.Tenant, MetaURL: q.MetaURL, Password: q.Password, Bucket: q.Bucket, AccessKey: q.AccessKey, SecretKey: q.SecretKey})
}

func (s *server) saveConnection(w http.ResponseWriter, r *http.Request, q externalInput) {
	id, err := s.connect(r.Context(), q)
	if errors.Is(err, os.ErrNotExist) && r.Method == http.MethodPut {
		problem(w, 404, "卷不存在")
		return
	}
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	status := http.StatusAccepted
	if q.Mode == "update" {
		status = http.StatusOK
	}
	if q.Mode == "attach" {
		w.Header().Set("Location", "/api/volumes/"+q.Name+"/connection")
		respond(w, http.StatusCreated, map[string]string{"id": id})
		return
	}
	jobReference(w, status, id)
}

func (s *server) submitJob(w http.ResponseWriter, r *http.Request) {
	var a jobSubmission
	if !body(w, r, &a) {
		return
	}
	id, e := s.start(r.PathValue("name"), action(a))
	if errors.Is(e, os.ErrNotExist) {
		problem(w, 404, "卷不存在")
		return
	}
	if errors.Is(e, errJobBusy) {
		problem(w, 409, e.Error())
		return
	}
	if e != nil {
		problem(w, 400, e.Error())
		return
	}
	jobReference(w, 202, id)
}
