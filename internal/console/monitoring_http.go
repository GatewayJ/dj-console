package console

import (
	"errors"
	"net/http"
	"time"

	"juicefs-console/internal/jfsclient"
)

func (s *server) registerMonitoring(mux routeRegistrar) {
	mux.HandleFunc("GET /api/monitoring", s.require(s.monitoring))
	mux.HandleFunc("GET /api/client-binary/info", s.require(s.clientBinaryInfo))
	mux.HandleFunc("GET /api/client-binary", s.require(s.clientBinary))
	mux.HandleFunc("POST /api/volumes/{name}/mount-token/rotate", s.require(s.changeMountToken(false)))
	mux.HandleFunc("POST /api/volumes/{name}/mount-token/revoke", s.require(s.changeMountToken(true)))
}

type monitoringResponse struct {
	SampledAt        time.Time
	ConsoleStartedAt time.Time `json:",omitzero"`
	External         bool
	Status           string
	Mounts           mountSnapshot
	Metadata         *jfsclient.MetadataSnapshot `json:",omitempty"`
}

// Join two independent observations without publishing any identifier that
// could be used to address a worker. A mount may disconnect between samples.
func (s *server) monitoring(w http.ResponseWriter, r *http.Request) {
	volume := r.URL.Query().Get("volume")
	if volume != "" {
		if _, err := s.lookup(volume); err != nil {
			problem(w, 404, "未找到卷")
			return
		}
	}
	out := monitoringResponse{ConsoleStartedAt: s.startedAt, External: s.externalMetadata, Mounts: s.mountSnapshot(), Status: "offline"}
	var client *jfsclient.MetadataClient
	if s.runtime != nil {
		client = s.runtime.Metadata
	}
	snapshot, err := client.Snapshot(r.Context())
	switch {
	case err == nil:
		out.Status = "online"
		sessions := make(map[string]*jfsclient.MetadataSession, len(snapshot.Sessions))
		for i := range snapshot.Sessions {
			m := &snapshot.Sessions[i]
			if m.Ref != "" {
				sessions[m.Ref] = m
			}
			m.Ref = ""
		}
		for i := range out.Mounts.Sessions {
			m := &out.Mounts.Sessions[i]
			if native := sessions[m.Ref]; native != nil && native.Volume == m.Volume {
				m.Metadata = native
			}
		}
		snapshot.Sessions = nil
		out.Metadata = &snapshot
	case !errors.Is(err, jfsclient.ErrMetadataOffline):
		out.Status = "unavailable"
	case !s.externalMetadata && len(out.Mounts.Sessions) == 0:
		out.Status = "idle"
	}
	out.SampledAt = time.Now().UTC()
	if volume != "" {
		sessions := make([]mountSessionSnapshot, 0)
		for _, m := range out.Mounts.Sessions {
			if m.Volume == volume {
				sessions = append(sessions, m)
			}
		}
		respond(w, 200, map[string]any{"SampledAt": out.SampledAt, "Status": out.Status, "Sessions": sessions, "Operations": snapshot.VolumeOperations[volume]})
		return
	}
	if out.Metadata != nil {
		out.Metadata.VolumeOperations = nil
	}
	respond(w, 200, out)
}
