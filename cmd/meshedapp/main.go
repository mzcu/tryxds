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
	"tryxds/internal/telemetry"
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
}

func main() {
	a := &app{
		self:    reply{Instance: os.Getenv("INSTANCE"), Service: os.Getenv("SERVICE"), DC: os.Getenv("DC"), Version: os.Getenv("VERSION")},
		sidecar: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 200}},
	}

	mux := http.NewServeMux()
	// Answered directly.
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) { a.respond(w, 200, a.self) })
	mux.HandleFunc("GET /work", a.work)
	// Answered after calling other services.
	mux.HandleFunc("GET /call/{service}", func(w http.ResponseWriter, r *http.Request) {
		a.call(w, r, r.PathValue("service"), "/hello")
	})
	mux.HandleFunc("GET /chain", a.chain)

	go func() {
		addr := fmt.Sprintf(":%d", mesh.TelemetryPort)
		log.Fatal(http.ListenAndServe(addr, http.HandlerFunc(a.telemetry)))
	}()
	log.Fatal(http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", mesh.AppPort), a.count(mux)))
}

// work takes ?ms= milliseconds, or a few by default.
func (a *app) work(w http.ResponseWriter, r *http.Request) {
	ms, err := strconv.Atoi(r.FormValue("ms"))
	if err != nil || ms < 0 {
		ms = 5 + rand.IntN(15)
	}
	simulateWork(r.Context(), time.Duration(ms)*time.Millisecond)
	a.respond(w, 200, a.self)
}

// chain works a little, then calls the first service in ?via= with the rest of the list.
func (a *app) chain(w http.ResponseWriter, r *http.Request) {
	simulateWork(r.Context(), time.Duration(5+rand.IntN(15))*time.Millisecond)
	next, rest, _ := strings.Cut(r.FormValue("via"), ",")
	if next == "" {
		a.respond(w, 200, a.self)
		return
	}
	a.call(w, r, next, "/chain?via="+rest)
}

// call passes on the upstream's status, so a failure stays visible up the chain.
// It gives up when the caller does, because it uses the incoming request's context.
func (a *app) call(w http.ResponseWriter, r *http.Request, service, path string) {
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

func (a *app) telemetry(w http.ResponseWriter, _ *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	_ = json.NewEncoder(w).Encode(telemetry.AppCounters{
		Requests:   a.requests.Load(),
		Errors:     a.errors.Load(),
		InFlight:   a.inFlight.Load(),
		Goroutines: runtime.NumGoroutine(),
		HeapBytes:  m.HeapAlloc,
	})
}

func simulateWork(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
