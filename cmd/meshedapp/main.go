// Command meshedapp is the demo application. It is reachable only through its
// sidecar, and calls other services only through its sidecar.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"tryxds/internal/mesh"
)

// reply identifies who answered, and who answered them.
type reply struct {
	Instance string          `json:"instance"`
	Service  string          `json:"service"`
	DC       string          `json:"dc"`
	Version  string          `json:"version"`
	Upstream json.RawMessage `json:"upstream,omitempty"`
	Error    string          `json:"error,omitempty"`
}

type app struct {
	self                       reply
	sidecar                    *http.Client
	requests, errors, inFlight atomic.Int64
	work                       pool
}

func main() {
	a := &app{
		self:    reply{Instance: os.Getenv("INSTANCE"), Service: os.Getenv("SERVICE"), DC: os.Getenv("DC"), Version: os.Getenv("VERSION")},
		sidecar: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 200}},
	}

	mux := http.NewServeMux()
	// Answered directly.
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) { a.respond(w, 200, a.self) })
	mux.HandleFunc("GET /work", a.sleep)
	// Answered after calling other services.
	mux.HandleFunc("GET /call/{service}", func(w http.ResponseWriter, r *http.Request) {
		a.call(w, r, deadlineOf(r), r.PathValue("service"), "/hello")
	})
	mux.HandleFunc("GET /chain", a.chain)

	go func() {
		addr := fmt.Sprintf(":%d", mesh.TelemetryPort)
		control := http.NewServeMux()
		control.HandleFunc("GET /{$}", a.telemetry)
		control.HandleFunc("PUT "+mesh.WorkPath, a.setWork)
		log.Fatal(http.ListenAndServe(addr, control))
	}()
	log.Fatal(http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", mesh.AppPort), a.count(mux)))
}

// sleep takes ?ms= milliseconds, or a few by default.
func (a *app) sleep(w http.ResponseWriter, r *http.Request) {
	ms, err := strconv.Atoi(r.FormValue("ms"))
	if err != nil || ms < 0 {
		ms = 5 + rand.IntN(15)
	}
	simulateWork(r.Context(), time.Duration(ms)*time.Millisecond)
	a.respond(w, 200, a.self)
}

// chain works a little, or as mesh.Work says, then calls the first service in ?via= with
// the rest of the list.
func (a *app) chain(w http.ResponseWriter, r *http.Request) {
	deadline := deadlineOf(r)
	out := a.self
	switch a.work.do(r.Context(), deadline) {
	case unlimited:
		simulateWork(r.Context(), time.Duration(5+rand.IntN(15))*time.Millisecond)
	case queueFull:
		out.Error = "overloaded: too many requests are waiting"
		a.respond(w, 503, out)
		return
	case expired:
		out.Error = "too little time left to finish this"
		a.respond(w, 504, out)
		return
	}
	next, rest, _ := strings.Cut(r.FormValue("via"), ",")
	if next == "" {
		a.respond(w, 200, a.self)
		return
	}
	a.call(w, r, deadline, next, "/chain?via="+rest)
}

// deadlineOf returns when the caller stops waiting, or zero if it did not say.
func deadlineOf(r *http.Request) time.Time {
	ms, err := strconv.Atoi(r.Header.Get(mesh.RemainingHeader))
	if err != nil {
		return time.Time{}
	}
	return time.Now().Add(time.Duration(ms) * time.Millisecond)
}

// call passes on the upstream's status, so a failure stays visible up the chain.
// It gives up when the caller does, because it uses the incoming request's context.
// The sidecar gets what is left until the deadline, unless that is zero.
func (a *app) call(w http.ResponseWriter, r *http.Request, deadline time.Time, service, path string) {
	out := a.self
	url := fmt.Sprintf("http://127.0.0.1:%d%s", mesh.OutboundPort, path)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, url, nil)
	if err != nil {
		out.Error = err.Error()
		a.respond(w, 400, out)
		return
	}
	req.Host = service // the sidecar routes on this
	for _, name := range []string{"x-request-id", mesh.UserHeader, mesh.DtabHeader} {
		if v := r.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}

	if !deadline.IsZero() {
		left := time.Until(deadline).Milliseconds()
		if left <= 0 { // for Envoy, 0 would be no limit
			out.Error = "no time left to call " + service
			a.respond(w, 504, out)
			return
		}
		req.Header.Set(mesh.TimeoutHeader, strconv.FormatInt(left, 10))
	}

	res, err := a.sidecar.Do(req)
	if err != nil {
		out.Error = err.Error()
		a.respond(w, 502, out)
		return
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		out.Error = err.Error()
		a.respond(w, 502, out)
		return
	}
	if json.Valid(body) {
		out.Upstream = body
	}
	if res.StatusCode != 200 {
		out.Error = fmt.Sprintf("%s: %s", service, res.Status)
		if out.Upstream == nil && len(body) > 0 { // from a sidecar, not an app
			out.Error += ": " + strings.TrimSpace(string(body))
		}
	}
	a.respond(w, res.StatusCode, out)
}

func (a *app) respond(w http.ResponseWriter, status int, body reply) {
	if status >= 500 {
		a.errors.Add(1)
	}
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (a *app) count(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.requests.Add(1)
		a.inFlight.Add(1)
		defer a.inFlight.Add(-1)
		next.ServeHTTP(w, r)
	})
}

func (a *app) setWork(w http.ResponseWriter, r *http.Request) {
	var work mesh.Work
	if err := json.NewDecoder(r.Body).Decode(&work); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.work.set(work)
}

func (a *app) telemetry(w http.ResponseWriter, _ *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	c := a.work.counters()
	c.Requests = a.requests.Load()
	c.Errors = a.errors.Load()
	c.InFlight = a.inFlight.Load()
	c.Goroutines = runtime.NumGoroutine()
	c.HeapBytes = m.HeapAlloc
	_ = json.NewEncoder(w).Encode(c)
}

func simulateWork(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
