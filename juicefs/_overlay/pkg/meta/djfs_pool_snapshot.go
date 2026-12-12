//go:build !nopg

package meta

import (
	"database/sql"
	"slices"
	"sort"
	"time"

	"github.com/juicedata/juicefs/pkg/djfsmonitor"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

type sessionRetries struct {
	counter *prometheus.CounterVec
	session *djfsmonitor.Session
}

// Collect only the in-memory JuiceFS retry counters for active mounts.
// Gathering all native collectors would trigger fresh SQL queries.
func poolRetries(counters []sessionRetries) uint64 {
	if len(counters) == 0 {
		return 0
	}
	samples := make(chan prometheus.Metric, 16)
	go func() {
		defer close(samples)
		for _, counter := range counters {
			counter.counter.Collect(samples)
			// A delimiter keeps the samples associated with their session,
			// using a single collector goroutine for the entire pool.
			samples <- nil
		}
	}()
	var total uint64
	index := 0
	for sample := range samples {
		if sample == nil {
			index++
			continue
		}
		var m dto.Metric
		if sample.Write(&m) == nil {
			value := uint64(m.GetCounter().GetValue())
			if session := counters[index].session; session != nil {
				session.TxRetries += value
			}
			total += value
		}
	}
	return total
}

func (p *mountPool) observePools(workers []*worker, sessions map[*worker]*djfsmonitor.Session) []djfsmonitor.Pool {
	type poolSample struct {
		id      uint64
		refs    int
		volumes []string
		retries []sessionRetries
	}
	p.mu.Lock()
	byDB := make(map[*sql.DB]*poolSample, len(p.entries))
	for _, e := range p.entries {
		byDB[e.db] = &poolSample{id: e.id, refs: e.refs, volumes: []string{}}
	}
	p.mu.Unlock()
	for _, w := range workers {
		m, ok := w.native.(*dbMeta)
		if !ok {
			continue
		}
		sample := byDB[m.db.DB().DB]
		if sample == nil {
			continue
		}
		session := sessions[w]
		if session != nil {
			session.PoolID = sample.id
		}
		sample.volumes = append(sample.volumes, w.init.Name)
		if m.txRestart != nil {
			sample.retries = append(sample.retries, sessionRetries{m.txRestart, session})
		}
	}
	result := make([]djfsmonitor.Pool, 0, len(byDB))
	for db, sample := range byDB {
		stats := db.Stats()
		sort.Strings(sample.volumes)
		result = append(result, djfsmonitor.Pool{
			ID: sample.id, Volumes: slices.Compact(sample.volumes), References: sample.refs,
			Limit: stats.MaxOpenConnections, Open: stats.OpenConnections, InUse: stats.InUse, Idle: stats.Idle,
			WaitCount: stats.WaitCount, WaitMS: float64(stats.WaitDuration) / float64(time.Millisecond),
			TxRetries: poolRetries(sample.retries),
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
