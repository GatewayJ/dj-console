package console

import (
	"errors"
	"net/http"
	"os"

	"juicefs-console/internal/volumename"
)

func (s *server) registerVolumes(mux *http.ServeMux) {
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
	mux.HandleFunc("POST /api/create-defaults", s.require(func(w http.ResponseWriter, r *http.Request) {
		p := s.createDefaults
		type option struct{ Name, Endpoint string }
		options := make([]option, 0, len(p.Endpoints))
		for _, e := range p.Endpoints {
			options = append(options, option{e.Name, e.Endpoint})
		}
		mode := "shared"
		if p.OffersIndependentAccounts() {
			mode = "independent"
		}
		respond(w, 200, map[string]any{"AccountMode": mode, "MetaURL": p.MetaURL, "Password": p.MetaPassword, "Endpoints": options, "NamePattern": volumename.Pattern, "NameRule": volumename.Rule})
	}))
	mux.HandleFunc("POST /api/mount-password-preview", s.require(func(w http.ResponseWriter, r *http.Request) {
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
	}))
	mux.HandleFunc("POST /api/connections", s.require(func(w http.ResponseWriter, r *http.Request) {
		var q externalInput
		if !body(w, r, &q) {
			return
		}
		id, e := s.connect(r.Context(), q)
		if e != nil {
			problem(w, 400, e.Error())
			return
		}
		respond(w, 202, map[string]string{"id": id})
	}))
	mux.HandleFunc("POST /api/volumes/{name}/file-query", s.require(s.fileQuery))
	mux.HandleFunc("GET /api/volumes/{name}/{view}", s.require(s.inspect))
	mux.HandleFunc("POST /api/volumes/{name}/mount-guide", s.require(s.mountGuide))
	mux.HandleFunc("POST /api/volumes/{name}/actions", s.require(func(w http.ResponseWriter, r *http.Request) {
		var a action
		if !body(w, r, &a) {
			return
		}
		id, e := s.start(r.PathValue("name"), a)
		if errors.Is(e, os.ErrNotExist) {
			problem(w, 404, "卷不存在")
			return
		}
		if e != nil {
			problem(w, 400, e.Error())
			return
		}
		respond(w, 202, map[string]string{"id": id})
	}))
	mux.HandleFunc("POST /api/volumes/{name}/files", s.require(s.transferFile))
	mux.HandleFunc("GET /api/volumes/{name}/files", s.require(s.transferFile))
}
