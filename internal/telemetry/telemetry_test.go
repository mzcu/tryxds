package telemetry

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"tryxds/internal/mesh"
)

func TestSnapshotComputesRatesAndEdges(t *testing.T) {
	start := time.Now()
	c := NewCollector(func() []mesh.Instance {
		return []mesh.Instance{{ID: "a", IP: "10.0.0.1"}, {ID: "b", IP: "10.0.0.2"}, {ID: "down", IP: "10.0.0.3"}}
	})
	c.history["a"] = []sample{
		{at: start, counters: map[string]int64{statRequests: 100, stat5xx: 1}, hosts: map[string]hostCounters{"10.0.0.2": {total: 100}}},
		{at: start.Add(10 * time.Second), counters: map[string]int64{statRequests: 300, stat5xx: 41, statCancelled: 10},
			hosts: map[string]hostCounters{"10.0.0.2": {total: 200, failed: 10}, "127.0.0.1": {total: 300}, "10.0.0.3": {ejected: true}}},
	}

	got, edges := c.Snapshot()
	if s := got["a"].Sidecar; s.RPS != 20 || s.ErrorRate != 0.25 {
		t.Errorf("rps %v, error rate %v", s.RPS, s.ErrorRate)
	}
	if _, ok := got["down"]; ok {
		t.Error("unreachable instance has telemetry")
	}
	slices.SortFunc(edges, func(a, b Edge) int { return strings.Compare(a.Target, b.Target) })
	want := []Edge{{Source: "a", Target: "b", RPS: 10, ErrorRate: 0.1}, {Source: "a", Target: "down", Ejected: true}}
	if !slices.Equal(edges, want) {
		t.Errorf("edges = %+v", edges)
	}
}

// Numbers from a live sidecar whose callers hit their deadline.
func TestCancelledCallsCountAsFailed(t *testing.T) {
	const body = `{"cluster_statuses":[{"host_statuses":[{
		"address":{"socket_address":{"address":"10.0.0.2","port_value":15006}},
		"health_status":{"eds_health_status":"HEALTHY","failed_outlier_check":true},
		"stats":[{"name":"rq_total","value":"130"},{"name":"rq_success","value":"89"},
			{"name":"rq_error"},{"name":"rq_active","value":"1","type":"GAUGE"}]}]}]}`
	var j clustersJSON
	if err := json.Unmarshal([]byte(body), &j); err != nil {
		t.Fatal(err)
	}
	if got := j.parse()["10.0.0.2"]; got != (hostCounters{total: 130, failed: 40, ejected: true}) {
		t.Errorf("counters = %+v", got)
	}
}

func TestHostCountersRestartWithCluster(t *testing.T) {
	var h []sample
	for _, n := range []hostCounters{{total: 100, failed: 10}, {total: 120, failed: 12}, {total: 5, failed: 1}, {total: 25, failed: 1}} {
		h = append(h, sample{hosts: map[string]hostCounters{"10.0.0.2": n}})
	}
	if got := hostIncrease(h, "10.0.0.2"); got != (hostCounters{total: 45, failed: 3}) {
		t.Errorf("increase = %+v", got)
	}
}

func TestRateAfterCounterReset(t *testing.T) {
	if got := rate(500, 3, time.Second); got != 0 {
		t.Errorf("rate = %v", got)
	}
}

func TestParseStats(t *testing.T) {
	const body = `{"stats":[
		{"name":"http.inbound.downstream_rq_total","value":7},
		{"name":"cluster.orders.upstream_rq_retry","value":2},
		{"name":"cluster.orders.upstream_rq_retry_overflow","value":4},
		{"name":"cluster.orders.upstream_rq_active_overflow","value":6},
		{"name":"cluster.inventory.upstream_rq_retry","value":3},
		{"histograms":{"supported_quantiles":[0,50,95],"computed_quantiles":[
			{"name":"http.inbound.downstream_rq_time","values":[
				{"interval":1,"cumulative":1},{"interval":12.5,"cumulative":9},{"interval":null,"cumulative":30}]}]}}]}`
	var j statsJSON
	if err := json.Unmarshal([]byte(body), &j); err != nil {
		t.Fatal(err)
	}
	counters, p50, p95 := j.parse()
	if counters[statRequests] != 7 || counters[statRetries] != 5 || counters[statOverLimit] != 10 || p50 == nil || *p50 != 12.5 || p95 != nil {
		t.Errorf("counters %v, p50 %v, p95 %v", counters, p50, p95)
	}
}
