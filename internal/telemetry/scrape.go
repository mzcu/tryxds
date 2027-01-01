package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"tryxds/internal/mesh"
)

// AppCounters is what the demo app reports about itself.
type AppCounters struct {
	Requests   int64  `json:"requests"`
	Errors     int64  `json:"errors"`
	InFlight   int64  `json:"inFlight"`
	Goroutines int    `json:"goroutines"`
	HeapBytes  uint64 `json:"heapBytes"`

	// Only counted while the app's work is limited, see mesh.Work.
	Arrived  int64 `json:"arrived"`
	Rejected int64 `json:"rejected"` // the queue was full
	Expired  int64 `json:"expired"`  // turned down, as too little of the deadline was left
	Done     int64 `json:"done"`     // a worker was busy with it, also if it stopped early
	Wasted   int64 `json:"wasted"`   // part of Done: the caller had given up
	Busy     int64 `json:"busy"`     // workers in use now
	Queued   int64 `json:"queued"`   // waiting now
}

// ScrapeApp reads the counters of the app at an address.
func ScrapeApp(ctx context.Context, client *http.Client, ip string) (AppCounters, error) {
	var c AppCounters
	err := getJSON(ctx, client, fmt.Sprintf("http://%s:%d/", ip, mesh.TelemetryPort), &c)
	return c, err
}

// hostCounters are one sidecar's counts of requests to one upstream address.
type hostCounters struct {
	total, failed int64
	ejected       bool // currently, for failing too often
}

// sample is everything read from one instance at one moment.
type sample struct {
	at       time.Time
	counters map[string]int64 // sidecar stats by name
	p50, p95 *float64         // nil without recent requests
	hosts    map[string]hostCounters
	app      AppCounters
}

const (
	statRequests  = "http.inbound.downstream_rq_total"
	stat5xx       = "http.inbound.downstream_rq_5xx"
	statCancelled = "http.inbound.downstream_rq_rx_reset"
	statActive    = "http.inbound.downstream_rq_active"
	statDeadline  = "http.inbound.downstream_rq_max_duration_reached"
	statDelays    = "http.inbound.fault.delays_injected"
	statAborts    = "http.inbound.fault.aborts_injected"
	statConnected = "control_plane.connected_state"
	statRetries   = "upstream_rq_retry" // the sum over called services
	statOverLimit = "over_limit"        // calls and retries, the sum over called services
	statTime      = "http.inbound.downstream_rq_time"

	statsFilter = `^(http\.inbound\.(downstream_rq_(total|5xx|rx_reset|active|max_duration_reached|time)|fault\.(delays|aborts)_injected)|control_plane\.connected_state|cluster\.[^.]+\.upstream_rq_(retry|retry_overflow|active_overflow))$`
)

func scrape(ctx context.Context, client *http.Client, ip string) (sample, error) {
	s := sample{at: time.Now()}
	admin := fmt.Sprintf("http://%s:%d", ip, mesh.AdminPort)

	var stats statsJSON
	if err := getJSON(ctx, client, admin+"/stats?format=json&filter="+url.QueryEscape(statsFilter), &stats); err != nil {
		return s, err
	}
	s.counters, s.p50, s.p95 = stats.parse()

	var clusters clustersJSON
	if err := getJSON(ctx, client, admin+"/clusters?format=json", &clusters); err != nil {
		return s, err
	}
	s.hosts = clusters.parse()

	var err error
	s.app, err = ScrapeApp(ctx, client, ip)
	return s, err
}

func getJSON(ctx context.Context, client *http.Client, url string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(into)
}

// statsJSON is Envoy's /stats?format=json. Counters and gauges are separate
// elements of the list, and all histograms share one element.
type statsJSON struct {
	Stats []struct {
		Name       string `json:"name"`
		Value      int64  `json:"value"`
		Histograms *struct {
			SupportedQuantiles []float64 `json:"supported_quantiles"`
			ComputedQuantiles  []struct {
				Name   string `json:"name"`
				Values []struct {
					Interval *float64 `json:"interval"` // since the last stats flush, 5s by default
				} `json:"values"`
			} `json:"computed_quantiles"`
		} `json:"histograms"`
	} `json:"stats"`
}

func (j statsJSON) parse() (counters map[string]int64, p50, p95 *float64) {
	counters = map[string]int64{}
	for _, s := range j.Stats {
		if s.Histograms == nil {
			switch {
			case strings.HasSuffix(s.Name, "_overflow"):
				counters[statOverLimit] += s.Value
			case strings.HasPrefix(s.Name, "cluster."):
				counters[statRetries] += s.Value
			default:
				counters[s.Name] = s.Value
			}
			continue
		}
		for _, h := range s.Histograms.ComputedQuantiles {
			if h.Name != statTime {
				continue
			}
			at := func(q float64) *float64 {
				if i := slices.Index(s.Histograms.SupportedQuantiles, q); i >= 0 && i < len(h.Values) {
					return h.Values[i].Interval
				}
				return nil
			}
			p50, p95 = at(50), at(95)
		}
	}
	return counters, p50, p95
}

// clustersJSON is the part of Envoy's /clusters?format=json used here.
type clustersJSON struct {
	ClusterStatuses []struct {
		HostStatuses []struct {
			Address struct {
				SocketAddress struct {
					Address string `json:"address"`
				} `json:"socket_address"`
			} `json:"address"`
			Stats []struct {
				Name  string `json:"name"`
				Value string `json:"value"` // absent when 0
			} `json:"stats"`
			Health struct {
				Ejected bool `json:"failed_outlier_check"`
			} `json:"health_status"`
		} `json:"host_statuses"`
	} `json:"cluster_statuses"`
}

func (j clustersJSON) parse() map[string]hostCounters {
	out := map[string]hostCounters{}
	for _, c := range j.ClusterStatuses {
		for _, h := range c.HostStatuses {
			stats := map[string]int64{}
			for _, s := range h.Stats {
				stats[s.Name], _ = strconv.ParseInt(s.Value, 10, 64)
			}
			total := stats["rq_total"]
			out[h.Address.SocketAddress.Address] = hostCounters{
				total: total,
				// Not rq_error: that leaves out requests cancelled because the
				// caller's own deadline passed.
				failed:  total - stats["rq_success"] - stats["rq_active"],
				ejected: h.Health.Ejected,
			}
		}
	}
	return out
}
