package console

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/storageiam"
	"juicefs-console/juicefs/_overlay/pkg/djfsmonitor"
)

// Counts cover actual AssumeRole calls during this Console process. A healthy
// configuration alone is not evidence that the remote provider is reachable.
type stsSnapshot struct {
	Issued, Failed uint64
	LastIssued     time.Time `json:",omitzero"`
	LastFailure    time.Time `json:",omitzero"`
	Expires        time.Time `json:",omitzero"`
}

func (s *stsSnapshot) observe(at, expires time.Time) {
	if expires.IsZero() {
		s.Failed++
		if s.LastFailure.Before(at) {
			s.LastFailure = at
		}
		return
	}
	s.Issued++
	if s.LastIssued.Before(at) {
		s.LastIssued = at
	}
}

func (s *stsSnapshot) includeExpiry(expiry time.Time) {
	if !expiry.IsZero() && (s.Expires.IsZero() || expiry.Before(s.Expires)) {
		s.Expires = expiry
	}
}

// Session-local values are owned by mountSession.stateMu. One expiration per
// concrete shard survives repeated refreshes and is freed with the session.
type sessionMetrics struct {
	lastPoll    time.Time
	rpcRetries  *uint64
	ref         string
	recoveredAt time.Time
	sts         stsSnapshot
	expires     map[string]time.Time
}

type mountMetrics struct {
	mu                                           sync.Mutex
	sts                                          stsSnapshot
	byEndpoint                                   map[string]stsSnapshot
	recovered, recoveryFailures, recoveryRetries uint64
	lastRecovery                                 time.Time
}

func (s *server) observeSTS(m *mountSession, bucket string, expires time.Time) {
	now := time.Now().UTC()
	m.stateMu.Lock()
	m.metrics.sts.observe(now, expires)
	if !expires.IsZero() {
		if m.metrics.expires == nil {
			m.metrics.expires = make(map[string]time.Time)
		}
		m.metrics.expires[bucket] = expires.UTC()
	}
	m.stateMu.Unlock()

	// The issuer request runs outside configGate. Only keep per-endpoint
	// counters for services still present after a configuration reload.
	s.configGate.RLock()
	defer s.configGate.RUnlock()
	r := &s.mounts.metrics
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sts.observe(now, expires)
	endpoint := m.storage.Endpoint
	if _, ok := r.byEndpoint[endpoint]; !ok {
		if _, err := s.createDefaults.EndpointFor(endpoint); err != nil {
			return
		}
		if r.byEndpoint == nil {
			r.byEndpoint = make(map[string]stsSnapshot)
		}
		maps.DeleteFunc(r.byEndpoint, func(key string, _ stsSnapshot) bool {
			_, err := s.createDefaults.EndpointFor(key)
			return err != nil
		})
	}
	counts := r.byEndpoint[endpoint]
	counts.observe(now, expires)
	r.byEndpoint[endpoint] = counts
}

func (r *mountMetrics) retryRecovery() {
	r.mu.Lock()
	r.recoveryRetries++
	r.mu.Unlock()
}

func (r *mountMetrics) finishRecovery(restored time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if restored.IsZero() {
		r.recoveryFailures++
		return
	}
	r.recovered++
	if r.lastRecovery.Before(restored) {
		r.lastRecovery = restored
	}
}

type mountSessionSnapshot struct {
	LastPoll              time.Time                  `json:",omitzero"`
	RPCRetries            *uint64                    `json:",omitempty"`
	Ref                   string                     `json:"-"`
	Metadata              *jfsclient.MetadataSession `json:",omitempty"`
	Volume, Access, State string
	LastActivity          time.Time `json:",omitzero"`
	RecoveredAt           time.Time `json:",omitzero"`
	ReadStreams           int
	STS                   stsSnapshot
}

type storageVolume struct {
	Name    string
	Buckets []string
}

type unboundVolume struct {
	Name, Reason string
}

type storageSnapshot struct {
	Name, Endpoint, ClientEndpoint string
	STSMode, STSEndpoint, Region   string
	STSConfigured                  bool
	STSProblem                     string `json:",omitempty"`
	Active                         int
	Volumes                        []storageVolume
	STS                            stsSnapshot
}

type volumeMountCounts struct{ Active, Recovering int }

type mountSnapshot struct {
	VolumeCounts                                 map[string]volumeMountCounts `json:",omitempty"`
	ChannelCounts                                map[string]int               `json:",omitempty"`
	Active, Recovering                           int
	Recovered, RecoveryFailures, RecoveryRetries uint64
	LastRecovery                                 time.Time `json:",omitzero"`
	STS                                          stsSnapshot
	Sessions                                     []mountSessionSnapshot
	Storage                                      []storageSnapshot
	UnboundVolumes                               []unboundVolume
}

func mountAccessName(access storageiam.Access) string {
	if access == storageiam.ReadWrite {
		return filesystem.MountReadWrite
	}
	return filesystem.MountReadOnly
}

func (m *mountSession) snapshot() (mountSessionSnapshot, bool) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.closed || m.process.Err() != nil {
		return mountSessionSnapshot{}, false
	}
	out := mountSessionSnapshot{
		LastPoll: m.metrics.lastPoll, RPCRetries: m.metrics.rpcRetries, Ref: m.metrics.ref, Volume: m.setting.Name, Access: mountAccessName(m.access), State: "active",
		LastActivity: m.lastUsed.UTC(), RecoveredAt: m.metrics.recoveredAt, STS: m.metrics.sts,
	}
	for _, expiry := range m.metrics.expires {
		out.STS.includeExpiry(expiry)
	}
	for _, cancel := range m.streamCancel {
		if cancel != nil {
			out.ReadStreams++
		}
	}
	return out, true
}

// The deployment parser canonicalizes each endpoint to scheme and host.
// Do not serialize StorageEndpoint, the volume format, or issuer errors.
func describeStorage(e deployment.StorageEndpoint) storageSnapshot {
	mode, endpoint, region, err := e.STS.Describe(e.Endpoint)
	out := storageSnapshot{
		Name: e.Name, Endpoint: e.Endpoint, ClientEndpoint: e.ClientEndpoint, STSMode: mode,
		STSEndpoint: endpoint, Region: region, Volumes: []storageVolume{},
	}
	if out.ClientEndpoint == "" {
		out.ClientEndpoint = out.Endpoint
	}
	switch {
	case err != nil && mode == "aws" && e.STS.RoleARN == "":
		out.STSProblem = "AWS AssumeRole 需要配置 sts.role_arn"
	case err != nil:
		out.STSProblem = "无法解析 STS 服务地址或签名区域"
	case e.AccessKey == "" || e.SecretKey == "":
		out.STSProblem = "缺少对象存储签发账号凭证"
	default:
		out.STSConfigured = true
	}
	return out
}

func mountSTSConfig(e deployment.StorageEndpoint) (mode, warning string) {
	desc := describeStorage(e)
	return desc.STSMode, desc.STSProblem
}

type storageHint struct {
	postgres     bool
	kind, bucket string
}

// Attached volumes can omit storage hints. Read their current binding from
// the live session without opening databases or decrypting catalog secrets.
func (s *server) registeredStorage() map[string]storageHint {
	s.mu.Lock()
	defer s.mu.Unlock()
	profiles := make(map[string]storageHint, len(s.profiles)+len(s.records.Connections))
	hint := func(p filesystem.Profile) storageHint {
		return storageHint{strings.HasPrefix(p.MetaURL, "postgres://"), p.Storage, p.Bucket}
	}
	for name, p := range s.profiles {
		if _, retired := s.records.RetiredProfiles[name]; !retired {
			profiles[name] = hint(p)
		}
	}
	for name, c := range s.records.Connections {
		profiles[name] = hint(c.Profile)
	}
	return profiles
}

// Called with configGate held by the authenticated API handler. Snapshotting
// never acquires a session lease, extends the idle timeout, or probes a worker.
func (s *server) mountSnapshot() mountSnapshot {
	return s.sampleMounts("", "", false, nil)
}

func channelName(session mountSessionSnapshot, channels map[string]djfsmonitor.Channel) string {
	if session.State == "recovering" {
		return "recovering"
	}
	if channel, ok := channels[session.Ref]; session.Ref != "" && ok && channel.Volume == session.Volume {
		switch channel.Reads {
		case 0:
			return "rpc"
		case djfsmonitor.DirectChannel:
			return "direct"
		case djfsmonitor.LocalChannel:
			return "local"
		case djfsmonitor.ProxyChannel:
			return "proxy"
		case djfsmonitor.DirectChannel | djfsmonitor.LocalChannel:
			return "direct+local"
		case djfsmonitor.DirectChannel | djfsmonitor.ProxyChannel:
			return "direct+proxy"
		case djfsmonitor.LocalChannel | djfsmonitor.ProxyChannel:
			return "local+proxy"
		case djfsmonitor.DirectChannel | djfsmonitor.LocalChannel | djfsmonitor.ProxyChannel:
			return "direct+local+proxy"
		}
	}
	if session.ReadStreams > 0 {
		return "stream"
	}
	return "unknown"
}

func (s *server) sampleMounts(view, volume string, recovery bool, channels map[string]djfsmonitor.Channel) mountSnapshot {
	out := mountSnapshot{Sessions: []mountSessionSnapshot{}, Storage: []storageSnapshot{}, UnboundVolumes: []unboundVolume{}}
	summary := view == "summary"
	detailsOnly := view == "sessions" || view == "operations" || volume != ""
	if summary {
		out.VolumeCounts = make(map[string]volumeMountCounts)
		out.ChannelCounts = make(map[string]int)
	}
	collect := func(session mountSessionSnapshot) {
		if summary {
			counts := out.VolumeCounts[session.Volume]
			if session.State == "recovering" {
				counts.Recovering++
			} else {
				counts.Active++
			}
			out.VolumeCounts[session.Volume] = counts
			out.ChannelCounts[channelName(session, channels)]++
		} else if view != "operations" && (volume == "" || session.Volume == volume) &&
			(!recovery || session.State == "recovering" || !session.RecoveredAt.IsZero()) {
			out.Sessions = append(out.Sessions, session)
		}
	}
	services := make(map[string]int)
	if !detailsOnly {
		for _, e := range s.createDefaults.Endpoints {
			services[e.Endpoint] = len(out.Storage)
			out.Storage = append(out.Storage, describeStorage(e))
		}
	}
	bindings := make(map[string]deployment.MountStorage)
	// A restored worker is published before its pending record disappears.
	// Prefer the live entry if both are visible during the same poll.
	pending := make(map[string]mountRecord)
	s.mounts.pending.Range(func(k, v any) bool {
		pending[k.(string)] = v.(mountRecord)
		return true
	})
	s.mounts.sessions.Range(func(k, v any) bool {
		delete(pending, k.(string))
		m := v.(*mountSession)
		session, ok := m.snapshot()
		if !ok {
			return true
		}
		collect(session)
		out.Active++
		if detailsOnly {
			return true
		}
		bindings[session.Volume] = m.storage
		out.STS.includeExpiry(session.STS.Expires)
		if index, ok := services[m.storage.Endpoint]; ok {
			service := &out.Storage[index]
			service.Active++
			service.STS.includeExpiry(session.STS.Expires)
		}
		return true
	})
	for _, r := range pending {
		out.Recovering++
		collect(mountSessionSnapshot{
			Ref: jfsclient.MetadataSessionRef(r.WorkerKey), Volume: r.Setting.Name, Access: mountAccessName(r.Access), State: "recovering",
		})
	}
	slices.SortFunc(out.Sessions, func(a, b mountSessionSnapshot) int {
		if a.Volume != b.Volume {
			return strings.Compare(a.Volume, b.Volume)
		}
		return strings.Compare(a.Ref, b.Ref)
	})

	if detailsOnly {
		return out
	}

	for name, profile := range s.registeredStorage() {
		if _, known := bindings[name]; known {
			continue
		}
		var reason string
		switch {
		case !profile.postgres:
			reason = "Token 挂载需要 PostgreSQL 元数据库"
		case profile.kind == "" || profile.bucket == "":
			reason = "卷登记中没有存储桶信息，挂载后可查看当前绑定"
		default:
			binding, err := s.createDefaults.MountStorage(profile.kind, profile.bucket, 0)
			if err == nil {
				bindings[name] = binding
				continue
			}
			reason = err.Error()
		}
		out.UnboundVolumes = append(out.UnboundVolumes, unboundVolume{name, reason})
	}
	for _, name := range slices.Sorted(maps.Keys(bindings)) {
		binding := bindings[name]
		if i, ok := services[binding.Endpoint]; ok {
			out.Storage[i].Volumes = append(out.Storage[i].Volumes, storageVolume{name, slices.Clone(binding.Buckets)})
		}
	}
	slices.SortFunc(out.UnboundVolumes, func(a, b unboundVolume) int { return strings.Compare(a.Name, b.Name) })

	metrics := &s.mounts.metrics
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	out.Recovered, out.RecoveryFailures, out.RecoveryRetries = metrics.recovered, metrics.recoveryFailures, metrics.recoveryRetries
	out.LastRecovery = metrics.lastRecovery
	earliest := out.STS.Expires
	out.STS = metrics.sts
	out.STS.Expires = earliest
	for i := range out.Storage {
		service := &out.Storage[i]
		stats := metrics.byEndpoint[service.Endpoint]
		stats.Expires = service.STS.Expires
		service.STS = stats
	}
	return out
}
