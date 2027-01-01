package incident

import (
	"math"
	"slices"
	"time"

	"tryxds/internal/mesh"
)

// View is everything about the incident that the UI and experiments need.
type View struct {
	Comparisons []Comparison `json:"comparisons"`
	Phases      []Phase      `json:"phases"`
	TrafficRPS  uint32       `json:"trafficRps"`
	// Slowdown is how many times longer inventory takes in the second phase.
	Slowdown int `json:"slowdown"`
	// CapacityRPS is what all inventory instances can do together while not slow.
	CapacityRPS float64 `json:"capacityRps"`
	Runs        []Run   `json:"runs"` // newest first
}

type Run struct {
	ID         int        `json:"id"`
	Protection Protection `json:"protection"`
	State      State      `json:"state"`
	Error      string     `json:"error"`
	// Second is the one in progress, 0 before the traffic starts.
	Second  int     `json:"second"`
	Points  []Point `json:"points"`
	Summary Summary `json:"summary"`
}

// Point is one second of a run. Requests belong to the second in which they were sent.
type Point struct {
	Second int      `json:"second"`
	Phase  string   `json:"phase"`
	Sent   int      `json:"sent"`
	OK     int      `json:"ok"`
	P50Ms  *float64 `json:"p50Ms"` // null without requests; failed ones count too
	P99Ms  *float64 `json:"p99Ms"`
	// The rest is about inventory, and null if an instance did not answer in time.
	Arrived  *int64 `json:"arrived"`  // calls, including retries
	Rejected *int64 `json:"rejected"` // because too many were waiting
	Expired  *int64 `json:"expired"`  // turned down, as too little time was left
	Done     *int64 `json:"done"`
	Wasted   *int64 `json:"wasted"` // part of done, for callers that had given up
	Queued   *int64 `json:"queued"` // at the end of the second
}

// Summary compares runs.
type Summary struct {
	// OK is the share of requests that succeeded, by phase.
	OK map[string]float64 `json:"ok"`
	// RecoverySeconds is how long after the slowdown it took until nearly all requests
	// succeeded and continued to. Null if they never did.
	RecoverySeconds *int `json:"recoverySeconds"`
	// AttemptsPerRequest is by phase as well: calls arriving at inventory per request.
	AttemptsPerRequest map[string]float64 `json:"attemptsPerRequest"`
	// Wasted is the share of inventory's work that was for callers that had given up.
	Wasted map[string]float64 `json:"wasted"`
}

// The mesh has recovered once this share of requests succeeds over this many seconds.
// Single seconds are too few requests to judge by.
const (
	recoveredShare   = 0.95
	recoveredSeconds = 5
)

func (r *Runner) View() View {
	s := settings(Unlimited, false)
	instances := 0
	for _, i := range mesh.InitialInstances() {
		if i.Service == victim {
			instances++
		}
	}
	v := View{
		Comparisons: Comparisons, Phases: script, TrafficRPS: s.TrafficRPS, Slowdown: slowdown,
		CapacityRPS: s.Work.Capacity() * float64(instances), Runs: []Run{},
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, run := range slices.Backward(r.runs) {
		v.Runs = append(v.Runs, run.view(time.Now()))
	}
	return v
}

func (r *run) view(now time.Time) Run {
	v := Run{ID: r.id, Protection: r.protection, State: r.state, Error: r.err, Points: []Point{}}
	known := len(r.seconds)
	if r.state == Running {
		elapsed := now.Sub(r.startedAt)
		v.Second = min(length(), int(elapsed/time.Second))
		// Later ones have requests that are not answered yet.
		known = min(known, max(0, int((elapsed-answerTime())/time.Second)))
	}
	for n := range r.seconds[:known] {
		v.Points = append(v.Points, r.seconds[n].point(n))
	}
	v.Summary = summarize(v.Points)
	return v
}

func (s *second) point(n int) Point {
	p := Point{Second: n, Phase: phaseAt(n), Sent: len(s.tookMs), OK: s.ok}
	if len(s.tookMs) > 0 {
		sorted := slices.Sorted(slices.Values(s.tookMs))
		p.P50Ms, p.P99Ms = quantile(sorted, 0.5), quantile(sorted, 0.99)
	}
	if s.sampled {
		diff := func(before, at int64) *int64 { d := at - before; return &d }
		p.Arrived = diff(s.before.arrived, s.at.arrived)
		p.Rejected = diff(s.before.rejected, s.at.rejected)
		p.Expired = diff(s.before.expired, s.at.expired)
		p.Done = diff(s.before.done, s.at.done)
		p.Wasted = diff(s.before.wasted, s.at.wasted)
		p.Queued = diff(0, s.at.queued)
	}
	return p
}

func phaseAt(second int) string {
	for _, p := range script {
		if second < p.Seconds {
			return p.Name
		}
		second -= p.Seconds
	}
	return ""
}

func quantile(sorted []float64, q float64) *float64 {
	n := max(0, int(math.Ceil(q*float64(len(sorted))))-1)
	return &sorted[n]
}

func summarize(points []Point) Summary {
	s := Summary{OK: map[string]float64{}, AttemptsPerRequest: map[string]float64{}, Wasted: map[string]float64{}}
	for _, phase := range script {
		var sent, ok int
		var arrived, done, wasted int64
		for _, p := range points {
			if p.Phase != phase.Name {
				continue
			}
			sent += p.Sent
			ok += p.OK
			if p.Arrived != nil {
				arrived += *p.Arrived
				done += *p.Done
				wasted += *p.Wasted
			}
		}
		if sent > 0 {
			s.OK[phase.Name] = float64(ok) / float64(sent)
			s.AttemptsPerRequest[phase.Name] = float64(arrived) / float64(sent)
		}
		if done > 0 {
			s.Wasted[phase.Name] = float64(wasted) / float64(done)
		}
	}
	s.RecoverySeconds = recovery(points)
	return s
}

// recovery looks for the last stretch of seconds that was not good enough.
func recovery(points []Point) *int {
	after := slices.DeleteFunc(slices.Clone(points), func(p Point) bool { return p.Phase != "after" })
	if len(after) < recoveredSeconds {
		return nil
	}
	for n := len(after) - recoveredSeconds; n >= 0; n-- {
		sent, ok := 0, 0
		for _, p := range after[n : n+recoveredSeconds] {
			sent += p.Sent
			ok += p.OK
		}
		if float64(ok) < recoveredShare*float64(sent) {
			if n == len(after)-recoveredSeconds {
				return nil
			}
			// The first second of the next stretch, which was good enough.
			n++
			return &n
		}
	}
	return new(int)
}
