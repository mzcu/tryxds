// Package fleet starts and stops instances without failing requests.
package fleet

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
)

const (
	maxInstances = 24
	startTimeout = 30 * time.Second
	// drainTime is for requests in progress when an instance is removed. Slower
	// ones are cut off.
	drainTime = 5 * time.Second
)

// Runner runs the containers of an instance.
type Runner interface {
	// Start returns the instance with its address filled in.
	Start(context.Context, mesh.Instance) (mesh.Instance, error)
	Remove(ctx context.Context, id string) error
	RemoveAll(context.Context) error
}

type Manager struct {
	ctx    context.Context
	runner Runner
	store  *mesh.Store
	// waitReady blocks until an instance can take requests.
	waitReady func(context.Context, mesh.Instance) error
	drain     time.Duration

	mu      sync.Mutex
	closed  bool
	count   int
	numbers map[string]int // last one used, by service and datacenter
	work    sync.WaitGroup // starting and stopping instances
}

// New returns a manager that gives up on work in progress when ctx is done.
func New(ctx context.Context, runner Runner, store *mesh.Store) *Manager {
	return &Manager{
		ctx: ctx, runner: runner, store: store,
		waitReady: waitReady, drain: drainTime,
		numbers: map[string]int{},
	}
}

// StartInitial starts the instances that the mesh begins with.
func (m *Manager) StartInitial() error {
	initial := mesh.InitialInstances()
	errs := make([]error, len(initial))
	var wg sync.WaitGroup
	for n, i := range initial {
		wg.Go(func() { errs[n] = m.Add(i.Service, i.DC, i.Version) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// Add starts an instance and returns once it gets requests.
func (m *Manager) Add(service, dc, version string) error {
	i, err := m.reserve(service, dc, version)
	if err != nil {
		return err
	}
	defer m.work.Done()
	if err := m.start(i); err != nil {
		m.discard(i.ID)
		return fmt.Errorf("start %s: %w", i.ID, err)
	}
	slog.Info("started", "instance", i.ID)
	return nil
}

func (m *Manager) reserve(service, dc, version string) (mesh.Instance, error) {
	if !slices.Contains(mesh.Services, service) || !slices.Contains(mesh.Datacenters, dc) {
		return mesh.Instance{}, fmt.Errorf("no service %q in datacenter %q", service, dc)
	}
	if !slices.Contains(mesh.Versions(service), version) {
		return mesh.Instance{}, fmt.Errorf("%s has no version %q", service, version)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return mesh.Instance{}, errors.New("shutting down")
	}
	if m.count >= maxInstances {
		return mesh.Instance{}, fmt.Errorf("at most %d instances", maxInstances)
	}
	m.count++
	m.work.Add(1)
	// Numbers are not used again, so that an ID always means the same instance.
	name := mesh.IDPrefix(service, version) + dc
	m.numbers[name]++
	return mesh.Instance{
		ID: fmt.Sprintf("%s-%d", name, m.numbers[name]), Service: service, DC: dc, Version: version, Status: mesh.Starting,
	}, nil
}

func (m *Manager) start(i mesh.Instance) error {
	if m.ctx.Err() != nil {
		return m.ctx.Err()
	}
	// Not cancelled midway: Docker would still finish creating the container,
	// possibly after Close has looked for containers to remove.
	i, err := m.runner.Start(context.WithoutCancel(m.ctx), i)
	if err != nil {
		return err
	}
	// The sidecar needs its configuration to become ready, so it has to be in the
	// store before it can get requests.
	m.store.AddInstance(i)
	ctx, cancel := context.WithTimeout(m.ctx, startTimeout)
	defer cancel()
	if err := m.waitReady(ctx, i); err != nil {
		return err
	}
	return m.store.SetStatus(i.ID, mesh.Starting, mesh.Ready)
}

// Remove stops sending requests to an instance, and removes it once the ones in
// progress had time to finish. It does not wait for that.
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("shutting down")
	}
	if err := m.store.SetStatus(id, mesh.Ready, mesh.Stopping); err != nil {
		return err
	}
	m.work.Go(func() {
		select {
		case <-time.After(m.drain):
		case <-m.ctx.Done():
		}
		m.discard(id)
		slog.Info("removed", "instance", id)
	})
	return nil
}

func (m *Manager) discard(id string) {
	m.store.RemoveInstance(id)
	if err := m.runner.Remove(context.WithoutCancel(m.ctx), id); err != nil {
		slog.Error("remove containers", "instance", id, "err", err)
	}
	m.mu.Lock()
	m.count--
	m.mu.Unlock()
}

// Close waits for work in progress, which the manager's context should have ended,
// and removes all instances.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.work.Wait()
	return m.runner.RemoveAll(ctx)
}

func waitReady(ctx context.Context, i mesh.Instance) error {
	urls := []string{
		fmt.Sprintf("http://%s:%d/ready", i.IP, mesh.AdminPort), // 200 once Envoy has its configuration
		fmt.Sprintf("http://%s:%d/", i.IP, mesh.TelemetryPort),
	}
	for {
		if !slices.ContainsFunc(urls, func(url string) bool { return !answers(ctx, url) }) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("not ready: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func answers(ctx context.Context, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = res.Body.Close()
	return res.StatusCode == http.StatusOK
}
