// Package traffic generates load so the mesh has something to show.
package traffic

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	"tryxds/internal/mesh"
)

// users is how many different users the requests claim to be for.
const users = 100

// goldUsers is how many of them have the gold tier.
const goldUsers = 20

// Run sends requests through the whole service chain, entering at a random
// frontend's sidecar, at the rate in the current settings. Taking turns instead would
// keep all round robin load balancers in step, so that one frontend's requests always
// end up at the same instances. Arrivals are random too, as from independent users, so
// that there are short bursts. It reports every outcome, and blocks until ctx is done.
func Run(ctx context.Context, state func() mesh.State, report func(Outcome)) {
	client := &http.Client{
		Timeout:   60 * time.Second,
		Transport: &http.Transport{MaxIdleConnsPerHost: 200},
	}
	next := time.Now()
	for {
		st := state()
		entry := entries(st)
		wait := 100 * time.Millisecond // idle: check again for traffic to send
		if st.Settings.TrafficRPS > 0 && len(entry) > 0 {
			wait = time.Duration(rand.ExpFloat64() * float64(time.Second) / float64(st.Settings.TrafficRPS))
			go func() { report(get(ctx, client, chainURL(entry[rand.IntN(len(entry))]))) }()
		}
		// Schedule from the previous due time, so that late wakeups don't lower the rate.
		if next = next.Add(wait); time.Since(next) > time.Second {
			next = time.Now() // too far behind, for example after the machine slept
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
	}
}

// entries are the instances where requests can enter the mesh.
func entries(st mesh.State) []mesh.Instance {
	var ready []mesh.Instance
	for _, i := range st.Instances {
		if i.Service == mesh.Services[0] && i.Status == mesh.Ready {
			ready = append(ready, i)
		}
	}
	return ready
}

// chainURL is for a request that passes through all services.
func chainURL(entry mesh.Instance) string {
	return fmt.Sprintf("http://%s:%d/chain?via=%s", entry.IP, mesh.InboundPort, strings.Join(mesh.Services[1:], ","))
}

// Answer is the outcome of a single request.
type Answer struct {
	Status int     `json:"status"`
	Ms     float64 `json:"ms"`
	Body   string  `json:"body"` // JSON if an app answered, text if a sidecar did
}

// Send makes one request like those of Run, with an optional dtab-local header and the
// given other headers, instead of those about the user. It
// enters at the given instance, or at a random one if that is empty.
func Send(ctx context.Context, st mesh.State, entry, dtab string, headers map[string]string) (Answer, error) {
	ready := entries(st)
	if entry != "" {
		ready = slices.DeleteFunc(ready, func(i mesh.Instance) bool { return i.ID != entry })
	}
	if len(ready) == 0 {
		return Answer{}, fmt.Errorf("no ready %s instance to send the request to", mesh.Services[0])
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, chainURL(ready[rand.IntN(len(ready))]), nil)
	if err != nil {
		return Answer{}, err
	}
	if dtab != "" {
		req.Header.Set(mesh.DtabHeader, dtab)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	start := time.Now()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return Answer{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return Answer{}, err
	}
	return Answer{res.StatusCode, float64(time.Since(start).Microseconds()) / 1000, string(body)}, nil
}

// Outcome is what a generated request looked like to the user sending it.
type Outcome struct {
	SentAt time.Time
	Took   time.Duration
	OK     bool
}

func get(ctx context.Context, client *http.Client, url string) Outcome {
	o := Outcome{SentAt: time.Now()}
	o.OK = succeeds(ctx, client, url)
	o.Took = time.Since(o.SentAt)
	return o
}

func succeeds(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	user, tier := rand.IntN(users), "free"
	if user < goldUsers {
		tier = "gold"
	}
	req.Header.Set(mesh.UserHeader, fmt.Sprintf("user-%d", user))
	req.Header.Set(mesh.TierHeader, tier)
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	_, err = io.Copy(io.Discard, res.Body)
	return err == nil && res.StatusCode == http.StatusOK
}
