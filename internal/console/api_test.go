package console

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type apiPatterns map[string]bool

func (p apiPatterns) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	p[pattern] = true
}

func TestOpenAPIMatchesRoutes(t *testing.T) {
	var spec struct {
		Paths      map[string]map[string]json.RawMessage
		Components struct {
			Schemas struct {
				JobRequest struct {
					OneOf []struct {
						Properties map[string]struct{ Enum []string }
					}
				}
			}
		}
	}
	if err := json.Unmarshal(openAPI, &spec); err != nil {
		t.Fatal(err)
	}
	actual, documented := apiPatterns{}, apiPatterns{}
	new(server).registerAPI(actual)
	for path, item := range spec.Paths {
		for method := range item {
			if method != "parameters" {
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}
	if !maps.Equal(actual, documented) {
		for k := range actual {
			if !documented[k] {
				t.Errorf("undocumented route %s", k)
			}
		}
		for k := range documented {
			if !actual[k] {
				t.Errorf("missing route %s", k)
			}
		}
	}
	for _, variant := range spec.Components.Schemas.JobRequest.OneOf {
		for _, op := range variant.Properties["Op"].Enum {
			for _, key := range strings.Fields(jobFields(op)) {
				if _, ok := variant.Properties[key]; !ok {
					t.Errorf("%s missing field %s", op, key)
				}
			}
			for key := range variant.Properties {
				if key != "Op" && !slices.Contains(strings.Fields(jobFields(op)), key) {
					t.Errorf("%s documents unused field %s", op, key)
				}
			}
		}
	}
}

func TestHTTPResourceSemantics(t *testing.T) {
	s := server{admin: "admin", passwordHash: sha256.Sum256([]byte("fixture")), sessions: map[[32]byte]time.Time{}, jobList: []job{{ID: "test-id", State: "succeeded", Action: "mkdir"}}}
	h := s.routes()
	var session *http.Cookie
	call := func(method, path, data, origin string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(data))
		if data != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if session != nil {
			req.AddCookie(session)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: %d, expected %d", method, path, rec.Code, status)
		}
		if status >= 400 && !json.Valid(rec.Body.Bytes()) {
			t.Errorf("expected JSON error: %s", rec.Body.String())
		}
		return rec
	}
	call("GET", "/api/session", "", "", 401)
	rec := call("POST", "/api/session", `{"Name":"admin","Password":"fixture"}`, "", 200)
	session = rec.Result().Cookies()[0]
	if rec.Body.String() != `{"Name":"admin"}`+"\n" {
		t.Fatalf("unexpected session: %s", rec.Body.String())
	}
	call("GET", "/api/session", "", "", 200)
	call("GET", "/api/volume-defaults", "", "", 200)
	call("GET", "/api/jobs/test-id", "", "", 200)
	call("GET", "/api/jobs/absent", "", "", 404)
	call("GET", "/api/jobs/test-id/artifact", "", "", 404)
	call("GET", "/api/jobs?group=invalid", "", "", 400)
	call("POST", "/api/volumes/demo/jobs", `{"Op":"mkdir","SID":4}`, "", 400)
	call("POST", "/api/volumes/demo/jobs", `{"Op":"mkdir","Path":"/example"}`, "", 404)
	call("PUT", "/api/config", "{}", "https://other.example", 403)
	call("PUT", "/api/config", "", "", 415)
	call("GET", "/api/volumes/missing/unknown", "", "", 404)
	rec = call("PATCH", "/api/session", "", "", 405)
	if !strings.Contains(rec.Header().Get("Allow"), "DELETE") {
		t.Error("missing Allow header")
	}
	call("DELETE", "/api/session", "", "https://other.example", 403)
	rec = call("DELETE", "/api/session", "", "", 204)
	if rec.Body.Len() != 0 {
		t.Error("unexpected logout payload")
	}
	call("GET", "/api/session", "", "", 401)
}
