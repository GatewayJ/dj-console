package console

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

//go:embed schema-model.json
var schemaModel []byte

// The schema diagram needs database names, not connection addresses or credentials.
func schemaDatabaseName(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "postgres" {
		return ""
	}
	return strings.TrimPrefix(u.Path, "/")
}

func (s *server) registerDeployment(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/schema", s.require(func(w http.ResponseWriter, r *http.Request) {
		respond(w, 200, map[string]any{
			"model":           json.RawMessage(schemaModel),
			"consoleDatabase": schemaDatabaseName(s.stateConfig.URL),
			"catalog":         s.stateConfig.Schema + "." + s.stateConfig.Table,
			"volumeDatabase":  schemaDatabaseName(s.createDefaults.MetaURL),
		})
	}))
	mux.HandleFunc("POST /api/schema/{table}/cell", s.require(s.previewCell))
	mux.HandleFunc("GET /api/schema/{table}/rows", s.require(s.previewTable))
	mux.HandleFunc("GET /api/config", s.require(s.showConfig))
	mux.HandleFunc("POST /api/config", s.require(s.applyConfig))
	mux.HandleFunc("POST /api/config/reload", s.require(s.applyConfig))
}
