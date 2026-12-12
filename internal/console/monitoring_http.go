package console

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"juicefs-console/internal/jfsclient"
	"juicefs-console/juicefs/_overlay/pkg/djfsmonitor"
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

type monitorSessionPage struct {
	SampledAt               time.Time
	Status                  string
	Total, Offset, Unlinked int
	Sessions                []mountSessionSnapshot
}

type monitorQuery struct {
	view, volume  string
	recovery      bool
	offset, limit int
	sids          map[uint64]bool
}

func parseMonitorQuery(params url.Values) (monitorQuery, error) {
	q := monitorQuery{view: params.Get("view"), volume: params.Get("volume"), limit: 50}
	switch q.view {
	case "":
		return q, nil
	case "summary":
		if q.volume == "" {
			return q, nil
		}
	case "operations":
		if q.volume != "" {
			return q, nil
		}
	case "sessions":
		err := q.parseSessions(params)
		return q, err
	}
	return q, errors.New("监控视图参数无效")
}

func (q *monitorQuery) parseSessions(params url.Values) error {
	if params.Has("sids") {
		if q.volume == "" || params.Has("offset") || params.Has("limit") || params.Has("state") {
			return errors.New("卷会话筛选参数无效")
		}
		q.sids = make(map[uint64]bool)
		if params.Get("sids") == "" {
			return nil
		}
		ids := strings.Split(params.Get("sids"), ",")
		if len(ids) > 100 {
			return errors.New("每次最多查询 100 个 SID")
		}
		for _, id := range ids {
			sid, err := strconv.ParseUint(id, 10, 64)
			if err != nil || sid == 0 {
				return errors.New("会话 SID 无效")
			}
			q.sids[sid] = true
		}
		return nil
	}
	if params.Has("state") {
		if params.Get("state") != "recovery" {
			return errors.New("会话状态参数无效")
		}
		q.recovery = true
	}
	var err error
	if params.Has("offset") {
		q.offset, err = strconv.Atoi(params.Get("offset"))
		if err != nil || q.offset < 0 {
			return errors.New("会话分页起点无效")
		}
	}
	if params.Has("limit") {
		q.limit, err = strconv.Atoi(params.Get("limit"))
		if err != nil || q.limit < 1 || q.limit > 100 {
			return errors.New("每页会话数必须在 1 至 100 之间")
		}
	}
	return nil
}

// Select the page before collecting native worker details.
func (q monitorQuery) metadataRequest(mounts mountSnapshot) (url.Values, monitorSessionPage) {
	params := url.Values{}
	if q.view != "" {
		params.Set("view", q.view)
	}
	if q.volume != "" {
		params.Set("volume", q.volume)
	}
	page := monitorSessionPage{Sessions: []mountSessionSnapshot{}}
	if q.view != "sessions" {
		return params, page
	}
	if q.sids != nil {
		if len(q.sids) == 0 {
			params.Set("sid", "")
		}
		for sid := range q.sids {
			params.Add("sid", strconv.FormatUint(sid, 10))
		}
	} else {
		page.Total, page.Offset = len(mounts.Sessions), q.offset
		start := min(q.offset, page.Total)
		page.Sessions = mounts.Sessions[start : start+min(q.limit, page.Total-start)]
		for _, m := range page.Sessions {
			if m.Ref != "" {
				params.Add("ref", m.Ref)
			}
		}
	}
	return params, page
}

// Older Metadata Servers return complete sessions for every view.
func snapshotChannels(md jfsclient.MetadataSnapshot) map[string]djfsmonitor.Channel {
	if md.Channels != nil || len(md.Sessions) == 0 {
		return md.Channels
	}
	channels := make(map[string]djfsmonitor.Channel, len(md.Sessions))
	for _, m := range md.Sessions {
		channels[m.Ref] = djfsmonitor.Channel{Volume: m.Volume, Reads: djfsmonitor.ReadChannels(m.DirectReads, m.LocalReads, m.ProxyReads)}
	}
	return channels
}

// Join the two observations only when both the reference and volume match.
// Worker references are private to the Console and Metadata Server.
func joinMonitorSessions(rows []mountSessionSnapshot, native []jfsclient.MetadataSession) {
	byRef := make(map[string]*jfsclient.MetadataSession, len(native))
	for i := range native {
		m := &native[i]
		if m.Ref != "" {
			byRef[m.Ref] = m
			m.Ref = ""
		}
	}
	for i := range rows {
		m := &rows[i]
		if s := byRef[m.Ref]; s != nil && s.Volume == m.Volume {
			m.Metadata = s
		}
	}
}

func (p *monitorSessionPage) selectSIDs(rows []mountSessionSnapshot, sids map[uint64]bool, linkedRefs []string) {
	linked := make(map[string]bool, len(linkedRefs))
	for _, ref := range linkedRefs {
		linked[ref] = true
	}
	for _, m := range rows {
		if m.Metadata != nil && sids[m.Metadata.SID] {
			p.Sessions = append(p.Sessions, m)
		}
		if !linked[m.Ref] && (m.Metadata == nil || m.Metadata.SID == 0) {
			p.Unlinked++
		}
	}
	p.Total = len(p.Sessions)
}

func (s *server) monitoring(w http.ResponseWriter, r *http.Request) {
	q, err := parseMonitorQuery(r.URL.Query())
	if err != nil {
		problem(w, 400, err.Error())
		return
	}
	if q.volume != "" {
		if _, err := s.lookup(q.volume); err != nil {
			problem(w, 404, "未找到卷")
			return
		}
	}
	var client *jfsclient.MetadataClient
	if s.runtime != nil {
		client = s.runtime.Metadata
	}
	out := monitoringResponse{ConsoleStartedAt: s.startedAt, External: s.externalMetadata, Status: "offline"}
	if q.view != "summary" {
		out.Mounts = s.sampleMounts(q.view, q.volume, q.recovery, nil)
	}
	params, page := q.metadataRequest(out.Mounts)
	md, err := client.SnapshotView(r.Context(), params)
	if q.view == "summary" {
		out.Mounts = s.sampleMounts(q.view, "", false, snapshotChannels(md))
	}
	switch {
	case err == nil:
		out.Status = "online"
	case !errors.Is(err, jfsclient.ErrMetadataOffline):
		out.Status = "unavailable"
	case !s.externalMetadata && out.Mounts.Active+out.Mounts.Recovering == 0:
		out.Status = "idle"
	}
	out.SampledAt = time.Now().UTC()
	switch q.view {
	case "operations":
		respond(w, 200, map[string]any{"SampledAt": out.SampledAt, "Status": out.Status, "Operations": md.VolumeOperations[q.volume]})
		return
	case "sessions":
		page.Status, page.SampledAt = out.Status, out.SampledAt
		if q.sids == nil {
			joinMonitorSessions(page.Sessions, md.Sessions)
		} else {
			joinMonitorSessions(out.Mounts.Sessions, md.Sessions)
			page.selectSIDs(out.Mounts.Sessions, q.sids, md.LinkedRefs)
		}
		respond(w, 200, page)
		return
	case "":
		joinMonitorSessions(out.Mounts.Sessions, md.Sessions)
		if q.volume != "" {
			respond(w, 200, map[string]any{"SampledAt": out.SampledAt, "Status": out.Status, "Sessions": out.Mounts.Sessions, "Operations": md.VolumeOperations[q.volume]})
			return
		}
	}
	if err == nil {
		md.Sessions, md.Channels, md.LinkedRefs, md.VolumeOperations = nil, nil, nil, nil
		out.Metadata = &md
	}
	respond(w, 200, out)
}
