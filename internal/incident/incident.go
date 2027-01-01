// Package incident replays a retry storm and measures it.
//
// Inventory gets slow for a few seconds. Calls to it time out and are sent again, which
// gives it more work than it can do, so that calls keep timing out after it is fast again.
// The same script runs with different protections, to compare them.
package incident

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"tryxds/internal/mesh"
	"tryxds/internal/telemetry"
	"tryxds/internal/traffic"
)

// Protection is what keeps retries from overloading inventory.
type Protection string

const (
	Unlimited  Protection = "unlimited"
	FixedLimit Protection = "fixed_limit" // Envoy's default
	Budget     Protection = "budget"
	NoRetries  Protection = "no_retries"
	// AppStops leaves retries unlimited, but inventory drops calls whose caller gave up.
	AppStops Protection = "app_stops"
	// PassDeadline leaves retries unlimited, but tells inventory how long callers wait, so
	// that it turns calls down that it can't finish in time. It finishes all others.
	PassDeadline Protection = "pass_deadline"
	// PassDeadlineBudget is PassDeadline and Budget together.
	PassDeadlineBudget Protection = "pass_deadline_budget"
)

// Comparison is a question that runs with different protections answer.
type Comparison struct {
	Name        string       `json:"name"`
	Protections []Protection `json:"protections"`
}

// Each comparison starts with no protection.
var Comparisons = []Comparison{
	{"retries", []Protection{Unlimited, FixedLimit, Budget, NoRetries}},
	{"deadlines", []Protection{Unlimited, AppStops, PassDeadline, PassDeadlineBudget}},
}

func known(p Protection) bool {
	return slices.ContainsFunc(Comparisons, func(c Comparison) bool { return slices.Contains(c.Protections, p) })
}

// Phase is a part of the script.
type Phase struct {
	Name    string `json:"name"`
	Seconds int    `json:"seconds"`
}

// The script. Inventory is fine in the last phase, which shows if the mesh recovers.
var script = []Phase{{"before", 15}, {"slow", 15}, {"after", 45}}

const (
	victim = "inventory"
	// slowdown is how many times longer inventory takes in the second phase.
	slowdown = 3
	maxRuns  = 10 // the UI shows the latest with each protection, and polls all of them
	// settle is for sidecars to get new settings before the traffic starts.
	settle = 3 * time.Second
	// drainTimeout is for inventory to finish what an earlier run left behind.
	drainTimeout = 30 * time.Second
)

// settings are those of the script. Inventory can do about 170 requests per second in
// total, so that all traffic fits once, but not if most calls are sent three times.
func settings(p Protection, slow bool) mesh.Settings {
	s := mesh.DefaultSettings()
	s.TrafficRPS = 100
	s.DeadlineMs = 1000
	s.Retries = mesh.Retries{Service: victim, PerTryTimeoutMs: 200, Max: 2}
	s.Work = mesh.Work{Service: victim, MedianMs: 40, P99Ms: 150, Workers: 4, Queue: 100}
	if slow {
		s.Work.MedianMs *= slowdown
		s.Work.P99Ms *= slowdown
	}
	switch p {
	case Unlimited:
		s.Limits.Retries = 10_000
	case AppStops:
		s.Limits.Retries = 10_000
		s.Work.StopsWhenCancelled = true
	case PassDeadline:
		s.Limits.Retries = 10_000
		s.PassDeadline = true
	case PassDeadlineBudget:
		s.Limits.RetryBudgetPercent = 20
		s.PassDeadline = true
	case FixedLimit: // the default settings have it
	case Budget:
		s.Limits.RetryBudgetPercent = 20
	case NoRetries:
		s.Retries.Service = ""
	}
	return s
}

// Runner replays the incident, once at a time, and keeps the results in memory.
type Runner struct {
	ctx    context.Context
	store  *mesh.Store
	client *http.Client
	work   sync.WaitGroup

	mu     sync.Mutex
	runs   []*run // oldest first; only the last one can be in progress
	cancel context.CancelFunc
}

// run is in progress while state is Preparing or Running.
type run struct {
	id         int
	protection Protection
	state      State
	err        string
	startedAt  time.Time // when the traffic started; zero before
	seconds    []second
}

type State string

const (
	Preparing State = "preparing"
	Running   State = "running"
	Complete  State = "complete"
	Stopped   State = "stopped" // before its end
)

// second is what happened in one second of a run.
type second struct {
	tookMs     []float64 // of all requests sent in it
	ok         int
	before, at counts // of inventory, at its start and end
	sampled    bool
}

// counts are the sums over all inventory instances.
type counts struct{ arrived, rejected, expired, done, wasted, queued, busy int64 }

func NewRunner(ctx context.Context, store *mesh.Store) *Runner {
	return &Runner{ctx: ctx, store: store, client: &http.Client{Timeout: 900 * time.Millisecond}}
}

// Start begins a run and does not wait for its end.
func (r *Runner) Start(p Protection) error {
	if !known(p) {
		return fmt.Errorf("unknown protection %q", p)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		return errors.New("an incident is already running")
	}
	before := r.store.State()
	if !isInitial(before.Instances) {
		return errors.New("the incident needs the instances that the mesh starts with, all ready: remove added ones, or restart the mesh")
	}
	id := 1
	if len(r.runs) > 0 {
		id = r.runs[len(r.runs)-1].id + 1
	}
	now := &run{id: id, protection: p, state: Preparing}
	r.runs = append(r.runs, now)
	r.runs = r.runs[max(0, len(r.runs)-maxRuns):]
	ctx, cancel := context.WithCancel(r.ctx)
	r.cancel = cancel
	r.work.Go(func() {
		err := r.replay(ctx, now)
		r.store.Restore(before)
		cancel()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.cancel = nil
		now.state = Complete
		if err != nil {
			now.state = Stopped
			if !errors.Is(err, context.Canceled) {
				now.err = err.Error()
				slog.Error("incident", "err", err)
			}
		}
	})
	return nil
}

// Stop ends the run in progress, if any, and returns once the earlier settings are back.
func (r *Runner) Stop() {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	r.mu.Unlock()
	r.work.Wait()
}

// Busy reports whether a run is in progress. Changing the mesh would spoil it.
func (r *Runner) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancel != nil
}

// isInitial reports whether there are as many instances as the script was made for.
func isInitial(instances []mesh.Instance) bool {
	type kind struct{ service, dc, version string }
	n := map[kind]int{}
	for _, i := range mesh.InitialInstances() {
		n[kind{i.Service, i.DC, i.Version}]++
	}
	for _, i := range instances {
		if i.Status != mesh.Ready {
			return false
		}
		n[kind{i.Service, i.DC, i.Version}]--
	}
	for _, left := range n {
		if left != 0 {
			return false
		}
	}
	return true
}

func (r *Runner) replay(ctx context.Context, now *run) error {
	quiet := settings(now.protection, false)
	quiet.TrafficRPS = 0
	r.store.Restore(mesh.State{Settings: quiet}) // also removes faults of single instances
	if err := sleepUntil(ctx, time.Now().Add(settle)); err != nil {
		return err
	}
	last, err := r.drained(ctx)
	if err != nil {
		return err
	}

	start := time.Now()
	r.mu.Lock()
	now.startedAt = start
	now.state = Running
	r.mu.Unlock()
	end := 0
	for _, phase := range script {
		if err := r.store.SetSettings(settings(now.protection, phase.Name == "slow")); err != nil {
			return err
		}
		for range phase.Seconds {
			end++
			if err := sleepUntil(ctx, start.Add(time.Duration(end)*time.Second)); err != nil {
				return err
			}
			c, err := r.count(ctx)
			if err != nil {
				slog.Warn("incident: a second without counters", "err", err)
				continue
			}
			r.mu.Lock()
			s := now.second(end - 1)
			s.before, s.at, s.sampled = last, c, true
			r.mu.Unlock()
			last = c
		}
	}
	// For the last answers.
	return sleepUntil(ctx, time.Now().Add(answerTime()))
}

// answerTime is after how long all requests have been answered.
func answerTime() time.Duration {
	return time.Duration(settings(Unlimited, false).DeadlineMs)*time.Millisecond + 200*time.Millisecond
}

// drained waits until inventory has nothing left to do.
func (r *Runner) drained(ctx context.Context) (counts, error) {
	for timeout := time.Now().Add(drainTimeout); time.Now().Before(timeout); {
		c, err := r.count(ctx)
		if err == nil && c.busy+c.queued == 0 {
			return c, nil
		}
		if err := sleepUntil(ctx, time.Now().Add(200*time.Millisecond)); err != nil {
			return counts{}, err
		}
	}
	return counts{}, fmt.Errorf("%s did not finish its earlier work", victim)
}

func (r *Runner) count(ctx context.Context) (counts, error) {
	var sum counts
	for _, i := range r.store.State().Instances {
		if i.Service != victim {
			continue
		}
		c, err := telemetry.ScrapeApp(ctx, r.client, i.IP)
		if err != nil {
			return counts{}, err
		}
		sum.arrived += c.Arrived
		sum.rejected += c.Rejected
		sum.expired += c.Expired
		sum.done += c.Done
		sum.wasted += c.Wasted
		sum.queued += c.Queued
		sum.busy += c.Busy
	}
	return sum, nil
}

// Record takes the outcome of a generated request.
func (r *Runner) Record(o traffic.Outcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.runs) == 0 {
		return
	}
	now := r.runs[len(r.runs)-1]
	if now.state != Running || o.SentAt.Before(now.startedAt) {
		return
	}
	n := int(o.SentAt.Sub(now.startedAt) / time.Second)
	if n >= length() {
		return
	}
	s := now.second(n)
	s.tookMs = append(s.tookMs, float64(o.Took.Microseconds())/1000)
	if o.OK {
		s.ok++
	}
}

func (r *run) second(n int) *second {
	for len(r.seconds) <= n {
		r.seconds = append(r.seconds, second{})
	}
	return &r.seconds[n]
}

func length() int {
	sum := 0
	for _, p := range script {
		sum += p.Seconds
	}
	return sum
}

func sleepUntil(ctx context.Context, t time.Time) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(t)):
		return nil
	}
}
