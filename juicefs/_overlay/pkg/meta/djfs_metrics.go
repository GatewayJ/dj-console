package meta

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"google.golang.org/protobuf/proto"
)

// Use the native collectors where the PostgreSQL operations actually execute.
// Separate registries preserve the mount's NoBGJob/shared metrics setting.
type workerMetrics struct {
	local, shared *prometheus.Registry
}

func (m *workerMetrics) init(native Meta, shared bool) {
	m.local, m.shared = prometheus.NewRegistry(), prometheus.NewRegistry()
	native.InitMetrics(m.local)
	if shared {
		native.InitSharedMetrics(m.shared)
	}
}

func (w *worker) serveMetrics(out http.ResponseWriter, r *http.Request) {
	var shared bool
	if err := decode(r, &shared); err != nil {
		http.Error(out, "invalid metrics request", http.StatusBadRequest)
		return
	}
	reg := w.metrics.local
	if shared {
		reg = w.metrics.shared
	}
	families, err := reg.Gather()
	if err != nil {
		http.Error(out, "metadata metrics unavailable", http.StatusBadGateway)
		return
	}
	encoder := expfmt.NewEncoder(out, expfmt.FmtProtoDelim)
	for _, family := range families {
		if err := encoder.Encode(family); err != nil {
			return
		}
	}
}

type remoteMetrics struct {
	m      *rpcMeta
	shared bool
}

// Families with per-volume and per-operation labels are discovered during collection.
func (remoteMetrics) Describe(chan<- *prometheus.Desc) {}
func (c remoteMetrics) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(c.m.ctx, 5*time.Second)
	defer cancel()
	err := c.m.readReply(ctx, "Metrics", c.shared, func(body io.Reader) error {
		decoder := expfmt.NewDecoder(body, expfmt.FmtProtoDelim)
		for {
			family := new(dto.MetricFamily)
			if err := decoder.Decode(family); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
			for _, sample := range family.Metric {
				names := make([]string, len(sample.Label))
				for i, pair := range sample.Label {
					names[i] = pair.GetName()
				}
				ch <- remoteSample{prometheus.NewDesc(family.GetName(), family.GetHelp(), names, nil), sample}
			}
		}
	})
	if err != nil {
		ch <- prometheus.NewInvalidMetric(prometheus.NewInvalidDesc(fmt.Errorf("reading metadata metrics: %w", err)), err)
	}
}

type remoteSample struct {
	descriptor *prometheus.Desc
	data       *dto.Metric
}

func (s remoteSample) Desc() *prometheus.Desc { return s.descriptor }
func (s remoteSample) Write(out *dto.Metric) error {
	proto.Reset(out)
	proto.Merge(out, s.data)
	return nil
}

func (m *rpcMeta) InitMetrics(reg prometheus.Registerer) {
	if reg != nil {
		reg.MustRegister(remoteMetrics{m, false})
	}
}
func (m *rpcMeta) InitSharedMetrics(reg prometheus.Registerer) {
	if reg != nil {
		reg.MustRegister(remoteMetrics{m, true})
	}
}
