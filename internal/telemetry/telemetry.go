// Package telemetry turns counters scraped from sidecars and apps into rates.
package telemetry

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"tryxds/internal/mesh"
)

const (
	interval = 2 * time.Second
	window   = 10 * time.Second // rates are averages over this long
)

// Sidecar is the view from Envoy. It counts requests the app never sees, such
// as ones aborted by fault injection.
type Sidecar struct {
	RPS          float64  `json:"rps"`
	ErrorRate    float64  `json:"errorRate"` // fraction answered with 5xx or cancelled by the caller
	P50Ms        *float64 `json:"p50Ms"`
	P95Ms        *float64 `json:"p95Ms"`
	Active       int64    `json:"active"`
	DelayRPS     float64  `json:"delayRps"`     // delays injected
	AbortRPS     float64  `json:"abortRps"`     // failures injected
	DeadlineRPS  float64  `json:"deadlineRps"`  // requests cut off by the deadline here
	CancelledRPS float64  `json:"cancelledRps"` // requests the caller gave up on
	RetryRPS     float64  `json:"retryRps"`     // calls this instance made again
	OverLimitRPS float64  `json:"overLimitRps"` // calls and retries this instance could not make
	XDSConnected bool     `json:"xdsConnected"`
}

// App is the view from inside the application.
type App struct {
	RPS        float64 `json:"rps"`
	ErrorRate  float64 `json:"errorRate"`
	InFlight   int64   `json:"inFlight"`
	Goroutines int     `json:"goroutines"`
	HeapBytes  uint64  `json:"heapBytes"`
}

type Instance struct {
	Sidecar Sidecar `json:"sidecar"`
	App     App     `json:"app"`
}

// Edge is the traffic from one instance to another.
type Edge struct {
	Source    string  `json:"source"`
	Target    string  `json:"target"`
	RPS       float64 `json:"rps"`
	ErrorRate float64 `json:"errorRate"`
	Ejected   bool    `json:"ejected"` // the source avoids the target, which kept failing
}

// Collector scrapes all instances periodically.
type Collector struct {
	instances func() []mesh.Instance
	client    *http.Client

	mu      sync.Mutex
	history map[string][]sample // by instance ID, oldest first; absent while unreachable
}

func NewCollector(instances func() []mesh.Instance) *Collector {
	return &Collector{
		instances: instances,
		client:    &http.Client{Timeout: interval},
		history:   map[string][]sample{},
	}
}

// Run blocks until ctx is done.
func (c *Collector) Run(ctx context.Context) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		instances := c.instances()
		var wg sync.WaitGroup
		for _, i := range instances {
			wg.Go(func() { c.collect(ctx, i) })
		}
		wg.Wait()
		c.forgetExcept(instances)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// forgetExcept drops the history of instances that were removed.
func (c *Collector) forgetExcept(instances []mesh.Instance) {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.history, func(id string, _ []sample) bool {
		return !slices.ContainsFunc(instances, func(i mesh.Instance) bool { return i.ID == id })
	})
}

func (c *Collector) collect(ctx context.Context, i mesh.Instance) {
	s, err := scrape(ctx, c.client, i.IP)
	c.mu.Lock()
	defer c.mu.Unlock()
	h, known := c.history[i.ID]
	if err != nil {
		if known {
			slog.Warn("instance unreachable", "instance", i.ID, "err", err)
		}
		delete(c.history, i.ID)
		return
	}
	h = append(h, s)
	for s.at.Sub(h[0].at) > window {
		h = h[1:]
	}
	c.history[i.ID] = h
}

// Snapshot returns current telemetry. Unreachable instances are absent.
func (c *Collector) Snapshot() (map[string]Instance, []Edge) {
	byIP := map[string]string{}
	for _, i := range c.instances() {
		byIP[i.IP] = i.ID
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]Instance, len(c.history))
	edges := []Edge{}
	for id, h := range c.history {
		first, last := h[0], h[len(h)-1]
		out[id] = summarize(first, last)
		for ip := range last.hosts {
			target, ok := byIP[ip]
			if !ok {
				continue // the sidecar's own app, or the control plane
			}
			n := hostIncrease(h, ip)
			e := Edge{Source: id, Target: target}
			e.RPS = rate(0, n.total, last.at.Sub(first.at))
			e.ErrorRate = ratio(n.failed, n.total)
			e.Ejected = last.hosts[ip].ejected
			if e.RPS > 0 || e.Ejected {
				edges = append(edges, e)
			}
		}
	}
	return out, edges
}

// hostIncrease adds up the requests to one address over the samples. Envoy starts
// these counters again from 0 when a cluster's configuration changes.
func hostIncrease(h []sample, ip string) hostCounters {
	var sum hostCounters
	for i := 1; i < len(h); i++ {
		before, now := h[i-1].hosts[ip], h[i].hosts[ip]
		if now.total < before.total {
			before = hostCounters{}
		}
		sum.total += now.total - before.total
		sum.failed += now.failed - before.failed
	}
	return sum
}

func summarize(first, last sample) Instance {
	elapsed := last.at.Sub(first.at)
	delta := func(stat string) int64 { return last.counters[stat] - first.counters[stat] }
	perSecond := func(stat string) float64 { return rate(first.counters[stat], last.counters[stat], elapsed) }
	return Instance{
		Sidecar: Sidecar{
			RPS:          perSecond(statRequests),
			ErrorRate:    ratio(delta(stat5xx)+delta(statCancelled), delta(statRequests)),
			P50Ms:        last.p50,
			P95Ms:        last.p95,
			Active:       last.counters[statActive],
			DelayRPS:     perSecond(statDelays),
			AbortRPS:     perSecond(statAborts),
			DeadlineRPS:  perSecond(statDeadline),
			CancelledRPS: perSecond(statCancelled),
			RetryRPS:     perSecond(statRetries),
			OverLimitRPS: perSecond(statOverLimit),
			XDSConnected: last.counters[statConnected] == 1,
		},
		App: App{
			RPS:        rate(first.app.Requests, last.app.Requests, elapsed),
			ErrorRate:  ratio(last.app.Errors-first.app.Errors, last.app.Requests-first.app.Requests),
			InFlight:   last.app.InFlight,
			Goroutines: last.app.Goroutines,
			HeapBytes:  last.app.HeapBytes,
		},
	}
}

// rate is 0 when there is no elapsed time or the counter was reset by a restart.
func rate(before, now int64, elapsed time.Duration) float64 {
	if elapsed <= 0 || now < before {
		return 0
	}
	return float64(now-before) / elapsed.Seconds()
}

// ratio is capped at 1: a request counts when it starts but fails when it ends,
// so failures in a window can outnumber the requests started in it.
func ratio(part, whole int64) float64 {
	if part <= 0 || whole <= 0 {
		return 0
	}
	return min(1, float64(part)/float64(whole))
}
