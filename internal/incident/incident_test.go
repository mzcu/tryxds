package incident

import (
	"reflect"
	"testing"
	"time"

	"tryxds/internal/mesh"
	"tryxds/internal/traffic"
)

func TestSettingsAreValid(t *testing.T) {
	for _, c := range Comparisons {
		for _, p := range c.Protections {
			for _, slow := range []bool{false, true} {
				if err := settings(p, slow).Validate(); err != nil {
					t.Errorf("%s, slow %v: %v", p, slow, err)
				}
			}
		}
	}
}

// Without this the script shows nothing: inventory has to manage the traffic, but not
// together with all retries, and not while it is slow.
func TestOnlyRetriesOverloadHealthyInventory(t *testing.T) {
	perInstance := func(slow bool) float64 { return settings(Unlimited, slow).Work.Capacity() }
	s := settings(Unlimited, false)
	traffic := float64(s.TrafficRPS) / 2
	if c := perInstance(false); c < 1.2*traffic || c > float64(s.Retries.Max)*traffic {
		t.Errorf("capacity %v for %v requests/s", c, traffic)
	}
	if c := perInstance(true); c > traffic {
		t.Errorf("slow capacity %v for %v requests/s", c, traffic)
	}
}

// after returns a second of the last phase for each share of successful requests.
func after(percent ...int) []Point {
	var out []Point
	for n, ok := range percent {
		out = append(out, Point{Second: 30 + n, Phase: "after", Sent: 100, OK: ok})
	}
	return out
}

func TestRecovery(t *testing.T) {
	for name, c := range map[string]struct {
		points []Point
		want   int // -1 is never
	}{
		"at once":           {after(100, 99, 100, 100, 100, 100), 0},
		"later":             {after(0, 0, 100, 100, 100, 100, 100, 100), 2},
		"never":             {after(0, 0, 0, 0, 0, 0, 0), -1},
		"only for a moment": {after(100, 100, 100, 100, 100, 0, 0, 0), -1},
		"with a bad second": {after(0, 100, 100, 100, 80, 100, 100, 100, 100), 1},
		"not over yet":      {after(100, 100), -1},
	} {
		got := recovery(c.points)
		switch {
		case got == nil && c.want >= 0:
			t.Errorf("%s: never, want %d", name, c.want)
		case got != nil && *got != c.want:
			t.Errorf("%s: %d, want %d", name, *got, c.want)
		}
	}
}

func TestRunningViewLeavesOutUnansweredSeconds(t *testing.T) {
	start := time.Now()
	now := &run{state: Running, startedAt: start}
	r := &Runner{runs: []*run{now}}
	for n := range 4 {
		r.Record(traffic.Outcome{SentAt: start.Add(time.Duration(n)*time.Second + time.Millisecond), Took: 20 * time.Millisecond, OK: n != 1})
	}
	r.Record(traffic.Outcome{SentAt: start.Add(-time.Second)}) // from before the run
	v := now.view(start.Add(3500 * time.Millisecond))
	if len(v.Points) != 2 || v.Second != 3 {
		t.Fatalf("%d points at second %d", len(v.Points), v.Second)
	}
	if p := v.Points[1]; p.Sent != 1 || p.OK != 0 || *p.P99Ms != 20 || p.Arrived != nil {
		t.Errorf("second 1: %+v", p)
	}
	if got := v.Summary.OK["before"]; got != 0.5 {
		t.Errorf("ok = %v", got)
	}
}

func TestStartNeedsInitialInstances(t *testing.T) {
	store := mesh.NewStore(func(mesh.State) {})
	r := NewRunner(t.Context(), store)
	if err := r.Start(Unlimited); err == nil {
		t.Error("started without instances")
	}
	if err := r.Start("hope"); err == nil {
		t.Error("started with an unknown protection")
	}
}

func TestStopRestoresSettings(t *testing.T) {
	store := mesh.NewStore(func(mesh.State) {})
	for _, i := range mesh.InitialInstances() {
		i.Status = mesh.Ready
		store.AddInstance(i)
	}
	mine := mesh.DefaultSettings()
	mine.DeadlineMs = 123
	if err := store.SetSettings(mine); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(t.Context(), store)
	if err := r.Start(Budget); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(Budget); err == nil || !r.Busy() {
		t.Error("started twice")
	}
	r.Stop()
	if !reflect.DeepEqual(store.State().Settings, mine) || r.Busy() || r.View().Runs[0].State != Stopped {
		t.Errorf("after stop: %+v, %+v", store.State().Settings, r.View().Runs[0])
	}
}
