// Package djfsmonitor defines the read-only data shared by the paired
// Metadata Server and Console. Never include a DSN, worker key or mount token.
package djfsmonitor

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

type Snapshot struct {
	Version          string
	StartedAt        time.Time
	ReadPort         string
	PoolLimit        int
	LeaseSeconds     int
	Pools            []Pool
	Operations       []Operation
	VolumeOperations map[string][]Operation
	Sessions         []Session
}

type Pool struct {
	ID                                   uint64
	Volumes                              []string
	References, Limit, Open, InUse, Idle int
	WaitCount                            int64
	WaitMS                               float64
	TxRetries                            uint64
}

type Operation struct {
	Name                     string
	Calls, Failures          uint64
	QPS, P50MS, P95MS, P99MS float64
}

type Session struct {
	MeanMS                              float64
	Ref                                 string `json:",omitempty"`
	Volume                              string
	SID, PoolID                         uint64
	ReadOnly                            bool
	LastActivity                        time.Time
	HeartbeatSeconds, OpenCacheSeconds  float64
	Retries                             int
	NoBGJob                             bool
	AtimeMode                           string
	TxRetries                           uint64
	OpenFiles                           int
	Calls, Failures                     uint64
	LocalReads, DirectReads, ProxyReads int
}

func SessionRef(workerKey string) string {
	h := sha256.Sum256([]byte(workerKey))
	return hex.EncodeToString(h[:16])
}
