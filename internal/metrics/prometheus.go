package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type performance struct {
	Enabled   bool                `json:"enabled"`
	SampledAt time.Time           `json:"sampledAt,omitzero"`
	Values    map[string]*float64 `json:"values,omitempty"`
}

func Snapshot(ctx context.Context, endpoint, volume string) (performance, error) {
	out := performance{Enabled: endpoint != ""}
	if !out.Enabled {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	filter := fmt.Sprintf(`{vol_name=%q}[5m]`, volume)
	out.Values = map[string]*float64{}
	out.SampledAt = time.Now().UTC()
	for _, m := range []struct{ key, metric string }{
		{"ops", "juicefs_fuse_ops_durations_histogram_seconds_count"},
		{"read", "juicefs_fuse_read_size_bytes_sum"},
		{"write", "juicefs_fuse_written_size_bytes_sum"},
		{"p95", "juicefs_fuse_ops_durations_histogram_seconds_bucket"},
	} {
		query := "sum(rate(" + m.metric + filter + "))"
		if m.key == "p95" {
			query = "histogram_quantile(0.95,sum by (le)(rate(" + m.metric + filter + "))) * 1000"
		}
		addr := strings.TrimRight(endpoint, "/") + "/api/v1/query?" + url.Values{"query": {query}, "time": {out.SampledAt.Format(time.RFC3339Nano)}}.Encode()
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
		if e != nil {
			return out, errors.New("Prometheus 地址无效")
		}
		if token := os.Getenv("JFS_CONSOLE_PROMETHEUS_TOKEN"); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, e := client.Do(req)
		if e != nil {
			return out, errors.New("无法连接 Prometheus")
		}
		var report struct {
			Status string
			Data   struct {
				Result []struct{ Value []json.RawMessage }
			}
		}
		err := json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&report)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || report.Status != "success" {
			return out, errors.New("Prometheus 查询失败，请检查服务地址与权限")
		}
		out.Values[m.key] = nil
		if len(report.Data.Result) != 1 || len(report.Data.Result[0].Value) != 2 {
			continue
		}
		var str string
		if json.Unmarshal(report.Data.Result[0].Value[1], &str) != nil {
			continue
		}
		v, err := strconv.ParseFloat(str, 64)
		if err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			out.Values[m.key] = &v
		}
	}
	return out, nil
}
