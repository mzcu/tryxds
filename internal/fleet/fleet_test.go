package fleet

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tryxds/internal/mesh"
)

type fakeRunner struct {
	mu         sync.Mutex
	containers []string
}

func (r *fakeRunner) Start(_ context.Context, i mesh.Instance) (mesh.Instance, error) {
	time.Sleep(time.Second)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.containers = append(r.containers, i.ID)
	i.IP = "10.0.0.1"
	return i, nil
}

func (r *fakeRunner) Remove(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.containers = slices.DeleteFunc(r.containers, func(c string) bool { return c == id })
	return nil
}

func (r *fakeRunner) RemoveAll(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.containers = nil
	return nil
}

func (r *fakeRunner) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.containers)
}

// setup returns a manager whose instances take a second to start and one to become ready.
func setup(t *testing.T) (*Manager, *mesh.Store, *fakeRunner, context.CancelFunc) {
	ctx, cancel := context.WithCancel(t.Context())
	runner := &fakeRunner{}
	store := mesh.NewStore(func(mesh.State) {})
	m := New(ctx, runner, store)
	m.waitReady = func(ctx context.Context, _ mesh.Instance) error {
		select {
		case <-time.After(time.Second):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return m, store, runner, cancel
}

// statuses lists instances as "id status".
func statuses(s *mesh.Store) []string {
	var out []string
	for _, i := range s.State().Instances {
		out = append(out, i.ID+" "+string(i.Status))
	}
	return out
}

func expect(t *testing.T, s *mesh.Store, want ...string) {
	t.Helper()
	if got := statuses(s); !slices.Equal(got, want) {
		t.Errorf("instances = %v, want %v", got, want)
	}
}

func TestInstanceLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, store, runner, cancel := setup(t)
		defer cancel()

		go func() { _ = m.Add("orders", "west", "v1") }()
		time.Sleep(1500 * time.Millisecond)
		expect(t, store, "orders-west-1 starting")
		time.Sleep(time.Second)
		expect(t, store, "orders-west-1 ready")

		if err := m.Add("orders", "east", "v1"); err != nil {
			t.Fatal(err)
		}
		expect(t, store, "orders-east-1 ready", "orders-west-1 ready")

		if err := m.Remove("orders-west-1"); err != nil {
			t.Fatal(err)
		}
		if m.Remove("orders-west-1") == nil {
			t.Error("removed twice")
		}
		expect(t, store, "orders-east-1 ready", "orders-west-1 stopping")
		time.Sleep(drainTime + time.Second)
		expect(t, store, "orders-east-1 ready")
		if !slices.Equal(runner.list(), []string{"orders-east-1"}) {
			t.Errorf("containers = %v", runner.list())
		}

		// The number of a removed instance is not used again.
		if err := m.Add("orders", "west", "v1"); err != nil {
			t.Fatal(err)
		}
		expect(t, store, "orders-east-1 ready", "orders-west-2 ready")
	})
}

func TestFailedStartLeavesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, store, runner, cancel := setup(t)
		defer cancel()
		m.waitReady = func(context.Context, mesh.Instance) error { return errors.New("broken") }
		if m.Add("orders", "east", "v1") == nil {
			t.Error("no error")
		}
		expect(t, store)
		if len(runner.list()) != 0 || m.count != 0 {
			t.Errorf("containers %v, count %d", runner.list(), m.count)
		}
	})
}

func TestCloseDuringStartAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, runner, cancel := setup(t)
		if err := m.Add("orders", "east", "v1"); err != nil {
			t.Fatal(err)
		}
		if err := m.Remove("orders-east-1"); err != nil {
			t.Fatal(err)
		}
		go func() { _ = m.StartInitial() }()
		time.Sleep(500 * time.Millisecond) // containers are being created
		cancel()
		if err := m.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(runner.list()) != 0 {
			t.Errorf("left behind: %v", runner.list())
		}
		if m.Add("orders", "east", "v1") == nil {
			t.Error("added after closing")
		}
	})
}

func TestInstanceLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _, cancel := setup(t)
		defer cancel()
		var wg sync.WaitGroup
		var mu sync.Mutex
		failed := 0
		for range maxInstances + 2 {
			wg.Go(func() {
				if m.Add("orders", "east", "v1") != nil {
					mu.Lock()
					failed++
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if failed != 2 {
			t.Errorf("%d failed, want 2", failed)
		}
		if m.Add("nope", "east", "v1") == nil || m.Add("orders", "north", "v1") == nil || m.Add("frontend", "east", "v2") == nil {
			t.Error("unknown service, datacenter or version accepted")
		}
	})
}
