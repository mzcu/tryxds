// Package apps tells the demo apps how to work.
package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"tryxds/internal/mesh"
)

const retryAfter = 200 * time.Millisecond

// Configurer sends each app its mesh.Work whenever that changes.
type Configurer struct {
	client *http.Client
	latest chan mesh.State // holds at most one
}

func NewConfigurer() *Configurer {
	return &Configurer{client: &http.Client{Timeout: time.Second}, latest: make(chan mesh.State, 1)}
}

// Publish takes the new state of the mesh and does not wait for the apps to get it. It
// must not be called concurrently.
func (c *Configurer) Publish(st mesh.State) {
	select {
	case <-c.latest: // never sent, and out of date
	default:
	}
	c.latest <- st
}

// Run blocks until ctx is done.
func (c *Configurer) Run(ctx context.Context) {
	var st mesh.State
	sent := map[string]mesh.Work{} // by instance ID; absent is what an app starts with
	for {
		var retry <-chan time.Time
		if !c.send(ctx, st, sent) {
			retry = time.After(retryAfter)
		}
		select {
		case <-ctx.Done():
			return
		case st = <-c.latest:
		case <-retry:
		}
	}
}

// send returns false if an app could not be reached, for example as it is still starting.
func (c *Configurer) send(ctx context.Context, st mesh.State, sent map[string]mesh.Work) bool {
	maps.DeleteFunc(sent, func(id string, _ mesh.Work) bool {
		return !slices.ContainsFunc(st.Instances, func(i mesh.Instance) bool { return i.ID == id })
	})
	var mu sync.Mutex
	var wg sync.WaitGroup
	ok := true
	for _, i := range st.Instances {
		work := st.WorkFor(i)
		if sent[i.ID] == work || i.Status == mesh.Stopping {
			continue
		}
		wg.Go(func() {
			err := c.put(ctx, i.IP, work)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				slog.Warn("app did not take its work settings", "instance", i.ID, "err", err)
				ok = false
				return
			}
			sent[i.ID] = work
		})
	}
	wg.Wait()
	return ok
}

func (c *Configurer) put(ctx context.Context, ip string, work mesh.Work) error {
	body, err := json.Marshal(work)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s:%d%s", ip, mesh.TelemetryPort, mesh.WorkPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	return nil
}
