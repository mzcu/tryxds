// Package mesh holds the desired state of the mesh: instances and settings.
package mesh

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Ports used inside every instance's network namespace.
const (
	InboundPort   = 15006 // sidecar, traffic from other instances
	OutboundPort  = 15001 // sidecar, loopback only, traffic from the app
	AdminPort     = 15000 // sidecar admin, scraped by the control plane
	AppPort       = 8080  // app, loopback only, reachable only through the sidecar
	TelemetryPort = 9090  // app telemetry, scraped by the control plane
)

// WorkPath is where apps take their Work, at TelemetryPort.
const WorkPath = "/work"

// Services in call order: each one calls the next.
var Services = []string{"frontend", "orders", "inventory"}

// Versions lists what a service can run as. V2 gets only the calls that the canary
// settings send it. The first service has no other version, as nothing in the mesh
// calls it.
func Versions(service string) []string {
	if service == Services[0] {
		return []string{V1}
	}
	return []string{V1, V2}
}

const (
	V1 = "v1"
	V2 = "v2"
)

// IDPrefix is what the IDs of all instances of a version start with. Routes tell the
// versions apart by it, see DtabHeader.
func IDPrefix(service, version string) string {
	if version == V1 {
		return service + "-"
	}
	return service + "-" + version + "-"
}

var Datacenters = []string{"east", "west"}

// replicas is the number of instances of each service in each datacenter.
var replicas = map[string]int{"frontend": 1, "orders": 2, "inventory": 1}

// Status is where an instance is in its life. It has its configuration all along,
// but gets requests only while Ready.
type Status string

const (
	Starting Status = "starting"
	Ready    Status = "ready"
	Stopping Status = "stopping"
)

// Instance is one app with its sidecar.
type Instance struct {
	ID      string `json:"id"`
	Service string `json:"service"`
	DC      string `json:"dc"`
	Version string `json:"version"`
	IP      string `json:"ip"`
	Status  Status `json:"status"`
	// Properties are the instance's own, in the format of ParseProperties.
	Properties string `json:"properties"`
}

// Properties every instance has.
const (
	PropertyInstance = "instance"
	PropertyDC       = "dc"
	PropertyVersion  = "version"
	// PropertyLocation depends on the caller: Local in its datacenter, otherwise Remote.
	PropertyLocation = "location"
)

const (
	Local  = "local"
	Remote = "remote"
)

// AllProperties are the instance's own and the ones every instance has, without the one
// that depends on the caller.
func (i Instance) AllProperties() map[string]string {
	p, _ := ParseProperties(i.Properties) // checked when they were set
	p[PropertyInstance], p[PropertyDC], p[PropertyVersion] = i.ID, i.DC, i.Version
	return p
}

var property = regexp.MustCompile(`^([a-z][\w-]*)=([\w.-]+)$`)

// ParseProperties reads a list such as "tier=gold,rack=a1". It is never nil.
func ParseProperties(list string) (map[string]string, error) {
	out := map[string]string{}
	if list == "" {
		return out, nil
	}
	if len(list) > 500 {
		return out, fmt.Errorf("properties must be at most 500 characters")
	}
	for item := range strings.SplitSeq(list, ",") {
		m := property.FindStringSubmatch(item)
		if m == nil {
			return out, fmt.Errorf("%q must look like name=value, with a comma between several", item)
		}
		if _, twice := out[m[1]]; twice {
			return out, fmt.Errorf("%s is there twice", m[1])
		}
		out[m[1]] = m[2]
	}
	return out, nil
}

// ParseHeaders reads a list of headers in the format of ParseProperties. Apps pass only
// headers starting with x- on, so others would not reach all services.
func ParseHeaders(list string) (map[string]string, error) {
	h, err := ParseProperties(list)
	for name := range h {
		if !PassedOn(name) {
			return h, fmt.Errorf("header %q must start with x-, but not with x-envoy- or x-forwarded-", name)
		}
	}
	return h, err
}

// PassedOn reports whether apps copy a header of a request to the calls they make for it.
func PassedOn(header string) bool {
	h := strings.ToLower(header)
	return h == DtabHeader ||
		strings.HasPrefix(h, "x-") && !strings.HasPrefix(h, "x-envoy-") && !strings.HasPrefix(h, "x-forwarded-")
}

// compare orders instances by datacenter, service and number.
func compare(a, b Instance) int {
	return cmp.Or(
		slices.Index(Datacenters, a.DC)-slices.Index(Datacenters, b.DC),
		slices.Index(Services, a.Service)-slices.Index(Services, b.Service),
		len(a.ID)-len(b.ID), // 10 after 9
		cmp.Compare(a.ID, b.ID),
	)
}

// InitialInstances lists the instances to start, without IDs and addresses.
func InitialInstances() []Instance {
	var out []Instance
	for _, dc := range Datacenters {
		for _, svc := range Services {
			for range replicas[svc] {
				out = append(out, Instance{Service: svc, DC: dc, Version: V1})
			}
		}
	}
	return out
}

// Faults are injected by a sidecar into requests arriving at its instance.
type Faults struct {
	DelayMs      uint32 `json:"delayMs"`
	DelayPercent uint32 `json:"delayPercent"`
	AbortStatus  uint32 `json:"abortStatus"`
	AbortPercent uint32 `json:"abortPercent"`
}

func (f Faults) Validate() error {
	switch {
	case f.DelayMs > 30_000:
		return fmt.Errorf("delayMs must be at most 30000")
	case f.DelayPercent > 100 || f.AbortPercent > 100:
		return fmt.Errorf("percentages must be between 0 and 100")
	case f.AbortStatus < 400 || f.AbortStatus > 599:
		return fmt.Errorf("abortStatus must be between 400 and 599")
	}
	return nil
}

// Algorithm is how a sidecar picks an instance of the service it calls.
type Algorithm string

const (
	RoundRobin Algorithm = "round_robin"
	Random     Algorithm = "random"
	// RingHash keeps sending the same user to the same instance.
	RingHash Algorithm = "ring_hash"
	// LeastRequest takes the less busy of two instances picked at random, which
	// can both be the same one.
	LeastRequest Algorithm = "least_request"
	// LeastRequestFullScan takes the least busy of all instances.
	LeastRequestFullScan Algorithm = "least_request_full_scan"
)

// DtabHeader chooses the instances a request goes to, for example:
//
//	/s/orders => /i/orders-east-1; /s/inventory => /i/inventory-west-1
const DtabHeader = "dtab-local"

// UserHeader carries the user a request is for, which RingHash goes by.
const UserHeader = "x-user"

// TierHeader is on all generated requests: "gold" for some users, "free" for the others.
const TierHeader = "x-tier"

// Headers about the time a caller waits, in milliseconds. Envoy defines both.
const (
	// RemainingHeader is set by sidecars on calls while Settings.PassDeadline is on. With
	// retries it is about a single attempt.
	RemainingHeader = "x-envoy-expected-rq-timeout-ms"
	// TimeoutHeader is how an app tells its own sidecar the time left for a call.
	TimeoutHeader = "x-envoy-upstream-rq-timeout-ms"
)

type LoadBalancing struct {
	Algorithm Algorithm `json:"algorithm"`
	// LocalPercent is the share of calls that stay in the caller's datacenter. 0 is
	// no preference. With 100, others get calls only if no local instance is healthy.
	LocalPercent uint32 `json:"localPercent"`
	// WarmUpSeconds is how long a new instance takes to reach its full share. Random and
	// RingHash ignore it.
	WarmUpSeconds uint32 `json:"warmUpSeconds"`
}

func (l LoadBalancing) Validate() error {
	switch l.Algorithm {
	case RoundRobin, Random, RingHash, LeastRequest, LeastRequestFullScan:
	default:
		return fmt.Errorf("unknown load balancing algorithm %q", l.Algorithm)
	}
	if l.LocalPercent > 100 {
		return fmt.Errorf("localPercent must be at most 100")
	}
	if l.WarmUpSeconds > 600 {
		return fmt.Errorf("warmUpSeconds must be at most 600")
	}
	return nil
}

// Ejection makes each sidecar stop calling instances that keep failing.
type Ejection struct {
	Failures uint32 `json:"failures"` // in a row; 0 turns ejection off
	Seconds  uint32 `json:"seconds"`  // multiplied by how often the instance was ejected
}

func (e Ejection) Validate() error {
	if e.Failures > 1000 {
		return fmt.Errorf("ejection failures must be at most 1000")
	}
	if e.Seconds < 1 || e.Seconds > 300 {
		return fmt.Errorf("ejection seconds must be between 1 and 300")
	}
	return nil
}

// Limits are for one sidecar's calls to one service. Calls over a limit fail at once.
type Limits struct {
	Requests uint32 `json:"requests"` // at the same time
	Retries  uint32 `json:"retries"`  // at the same time
	// RetryBudgetPercent limits retries to a share of the requests in progress, but always
	// allows one. It replaces Retries unless it is 0.
	RetryBudgetPercent uint32 `json:"retryBudgetPercent"`
}

func (l Limits) Validate() error {
	if l.Requests < 1 || l.Requests > 10_000 || l.Retries > 10_000 {
		return fmt.Errorf("limits must be at most 10000, and at least 1 for requests")
	}
	if l.RetryBudgetPercent > 100 {
		return fmt.Errorf("retryBudgetPercent must be at most 100")
	}
	return nil
}

// Work is how long each request keeps the instances of one service busy, and how many
// requests they can work on. All other services take a few milliseconds and have no
// limit.
//
// Unless StopsWhenCancelled, work is finished even if the caller gave up, as in an
// application that does not notice. That is what lets a retry storm go on.
type Work struct {
	Service string `json:"service"` // empty turns it off
	// The times are spread log-normally, so that a few requests take much longer.
	MedianMs uint32 `json:"medianMs"`
	P99Ms    uint32 `json:"p99Ms"`
	Workers  uint32 `json:"workers"` // requests an instance works on at a time
	Queue    uint32 `json:"queue"`   // requests that wait for a worker; more get a 503
	// StopsWhenCancelled drops a request, waiting or in progress, once its caller gives up.
	StopsWhenCancelled bool `json:"stopsWhenCancelled"`
}

func (w Work) Validate() error {
	switch {
	case w.Service != "" && !slices.Contains(Services, w.Service):
		return fmt.Errorf("no service %q", w.Service)
	case w.MedianMs < 1 || w.P99Ms < w.MedianMs || w.P99Ms > 10_000:
		return fmt.Errorf("medianMs must be at least 1, and p99Ms between medianMs and 10000")
	case w.Workers < 1 || w.Workers > 1000:
		return fmt.Errorf("workers must be between 1 and 1000")
	case w.Queue > 10_000:
		return fmt.Errorf("queue must be at most 10000")
	}
	return nil
}

// sigma is the spread of the logarithm of the times.
func (w Work) sigma() float64 {
	const p99 = 2.326 // in standard deviations of a normal distribution
	return math.Log(float64(w.P99Ms)/float64(w.MedianMs)) / p99
}

// Time picks how long one request takes.
func (w Work) Time() time.Duration {
	ms := float64(w.MedianMs) * math.Exp(w.sigma()*rand.NormFloat64())
	return time.Duration(ms * float64(time.Millisecond))
}

// Capacity is how many requests per second one instance can finish.
func (w Work) Capacity() float64 {
	meanMs := float64(w.MedianMs) * math.Exp(w.sigma()*w.sigma()/2)
	return float64(w.Workers) * 1000 / meanMs
}

// Retries make sidecars repeat failed calls to one service, preferring another
// instance. They cover a single service because the same timeout at every hop would
// not work: an outer call starts first, so it would time out before inner retries.
type Retries struct {
	Service         string `json:"service"`         // empty turns retries off
	PerTryTimeoutMs uint32 `json:"perTryTimeoutMs"` // 0 waits for the deadline
	Max             uint32 `json:"max"`             // in addition to the first attempt
}

func (r Retries) Validate() error {
	switch {
	case r.Service != "" && !slices.Contains(Services, r.Service):
		return fmt.Errorf("no service %q", r.Service)
	case r.PerTryTimeoutMs > 60_000:
		return fmt.Errorf("perTryTimeoutMs must be at most 60000")
	case r.Max < 1 || r.Max > 5:
		return fmt.Errorf("retries max must be between 1 and 5")
	}
	return nil
}

// Canary decides which calls to one service go to its V2 instances.
type Canary struct {
	Service string `json:"service"` // empty sends nothing to V2
	Percent uint32 `json:"percent"` // share of calls
	// Mirror sends V2 only copies of that share and ignores its answers.
	Mirror bool   `json:"mirror"`
	Users  string `json:"users"` // always get V2; separated by commas
	// SwitchOnRetry makes a retry go to the version that was not tried yet, in both
	// directions. It needs retries for the service, and has no effect for Users.
	SwitchOnRetry bool `json:"switchOnRetry"`
}

var userList = regexp.MustCompile(`^([\w-]+(,[\w-]+)*)?$`)

func (c Canary) Validate() error {
	switch {
	case c.Service != "" && (!slices.Contains(Services, c.Service) || len(Versions(c.Service)) < 2):
		return fmt.Errorf("no canary for service %q", c.Service)
	case c.Percent > 100:
		return fmt.Errorf("canary percent must be at most 100")
	case len(c.Users) > 500 || !userList.MatchString(c.Users):
		return fmt.Errorf("canary users must be names separated by commas")
	}
	return nil
}

// Subsets send calls only to instances with certain properties.
type Subsets struct {
	Rules []SubsetRule `json:"rules"` // the first that fits a request counts
	// Fallback uses any instance if none has the properties, or all that do are ejected.
	// Otherwise the call fails.
	Fallback bool `json:"fallback"`
}

type SubsetRule struct {
	Service string `json:"service"` // the one called
	// Properties an instance must have, all of them. See ParseProperties.
	Properties string `json:"properties"`
	// Headers a request must have for the rule to apply. Empty is all requests.
	Headers string `json:"headers"`
	// Percent is the share of these requests that the rule applies to. The others go on to
	// the next rule.
	Percent uint32 `json:"percent"`
}

func (s Subsets) Validate() error {
	if len(s.Rules) > 20 {
		return fmt.Errorf("at most 20 subset rules")
	}
	for n, r := range s.Rules {
		if err := r.validate(); err != nil {
			return fmt.Errorf("subset rule %d: %w", n+1, err)
		}
	}
	return nil
}

func (r SubsetRule) validate() error {
	if !slices.Contains(Services[1:], r.Service) { // nothing in the mesh calls the first
		return fmt.Errorf("no calls to service %q", r.Service)
	}
	p, err := ParseProperties(r.Properties)
	if err != nil {
		return err
	}
	if len(p) == 0 {
		return fmt.Errorf("needs a property")
	}
	if v, ok := p[PropertyVersion]; ok && !slices.Contains(Versions(r.Service), v) {
		return fmt.Errorf("%s has no version %q", r.Service, v)
	}
	if l, ok := p[PropertyLocation]; ok && l != Local && l != Remote {
		return fmt.Errorf("location must be %s or %s", Local, Remote)
	}
	if r.Percent < 1 || r.Percent > 100 {
		return fmt.Errorf("percent must be between 1 and 100")
	}
	_, err = ParseHeaders(r.Headers)
	return err
}

// Settings apply to the whole mesh.
type Settings struct {
	DeadlineMs uint32 `json:"deadlineMs"` // 0 disables the deadline
	// PassDeadline tells each app how much of the deadline is left, and limits its calls to
	// that. Otherwise each sidecar starts the deadline anew. An app with limited Work also
	// turns requests down that it can't finish in time.
	PassDeadline  bool          `json:"passDeadline"`
	TrafficRPS    uint32        `json:"trafficRps"` // generated load, spread over frontends
	LoadBalancing LoadBalancing `json:"loadBalancing"`
	Retries       Retries       `json:"retries"`
	Ejection      Ejection      `json:"ejection"`
	Limits        Limits        `json:"limits"`
	Canary        Canary        `json:"canary"`
	Subsets       Subsets       `json:"subsets"`
	Work          Work          `json:"work"`
	Faults        Faults        `json:"faults"`
}

func (s Settings) Validate() error {
	if s.DeadlineMs > 60_000 {
		return fmt.Errorf("deadlineMs must be at most 60000")
	}
	if s.TrafficRPS > 200 {
		return fmt.Errorf("trafficRps must be at most 200")
	}
	return cmp.Or(s.LoadBalancing.Validate(), s.Retries.Validate(), s.Ejection.Validate(), s.Limits.Validate(), s.Canary.Validate(), s.Subsets.Validate(), s.Work.Validate(), s.Faults.Validate())
}

// DefaultSettings are the settings at startup. The limits are Envoy's defaults.
func DefaultSettings() Settings {
	return Settings{
		TrafficRPS:    20,
		LoadBalancing: LoadBalancing{Algorithm: RoundRobin},
		Retries:       Retries{PerTryTimeoutMs: 100, Max: 1},
		Ejection:      Ejection{Seconds: 15},
		Limits:        Limits{Requests: 1024, Retries: 3},
		Canary:        Canary{Percent: 5},
		Subsets:       Subsets{Rules: []SubsetRule{}},
		Work:          Work{MedianMs: 40, P99Ms: 150, Workers: 4, Queue: 100},
		Faults:        Faults{AbortStatus: 503},
	}
}

// State is a consistent copy of the store's contents.
type State struct {
	Settings  Settings
	Instances []Instance
	Overrides map[string]Faults // by instance ID
}

// WorkFor returns what an instance's app should do for each request. The service is
// empty if the instance has no limits.
func (s State) WorkFor(i Instance) Work {
	if s.Settings.Work.Service != i.Service {
		return Work{}
	}
	return s.Settings.Work
}

// FaultsFor returns the faults in effect for an instance.
func (s State) FaultsFor(id string) Faults {
	if f, ok := s.Overrides[id]; ok {
		return f
	}
	return s.Settings.Faults
}

// Store keeps the desired state in memory and reports every change.
type Store struct {
	mu       sync.Mutex
	state    State
	onChange func(State)
}

// NewStore calls onChange, in order, with the new state after each change.
func NewStore(onChange func(State)) *Store {
	return &Store{
		state: State{
			Settings:  DefaultSettings(),
			Overrides: map[string]Faults{},
		},
		onChange: onChange,
	}
}

func (s *Store) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copy()
}

func (s *Store) AddInstance(i Instance) {
	_ = s.update(func(st *State) error {
		st.Instances = append(st.Instances, i)
		slices.SortFunc(st.Instances, compare)
		return nil
	})
}

// SetStatus moves an instance from one status to another, and fails if it is not in
// the first.
func (s *Store) SetStatus(id string, from, to Status) error {
	return s.update(func(st *State) error {
		for n := range st.Instances {
			if i := &st.Instances[n]; i.ID == id && i.Status == from {
				i.Status = to
				return nil
			}
		}
		return fmt.Errorf("no %s instance %q", from, id)
	})
}

// SetProperties replaces an instance's own properties.
func (s *Store) SetProperties(id, properties string) error {
	p, err := ParseProperties(properties)
	if err != nil {
		return err
	}
	for _, name := range []string{PropertyInstance, PropertyDC, PropertyVersion, PropertyLocation} {
		if _, ok := p[name]; ok {
			return fmt.Errorf("%s is set for every instance and can't be changed", name)
		}
	}
	return s.update(func(st *State) error {
		n := slices.IndexFunc(st.Instances, func(i Instance) bool { return i.ID == id })
		if n < 0 {
			return fmt.Errorf("no instance %q", id)
		}
		st.Instances[n].Properties = properties
		return nil
	})
}

func (s *Store) RemoveInstance(id string) {
	_ = s.update(func(st *State) error {
		st.Instances = slices.DeleteFunc(st.Instances, func(i Instance) bool { return i.ID == id })
		delete(st.Overrides, id)
		return nil
	})
}

// ResetSettings restores the defaults and removes all overrides.
func (s *Store) ResetSettings() {
	_ = s.update(func(st *State) error {
		st.Settings = DefaultSettings()
		clear(st.Overrides)
		return nil
	})
}

func (s *Store) SetSettings(v Settings) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if v.Subsets.Rules == nil {
		v.Subsets.Rules = []SubsetRule{} // not null in JSON
	}
	return s.update(func(st *State) error {
		st.Settings = v
		return nil
	})
}

// Restore brings back the settings and overrides of an earlier state.
func (s *Store) Restore(earlier State) {
	_ = s.update(func(st *State) error {
		st.Settings = earlier.Settings
		st.Overrides = map[string]Faults{}
		maps.Copy(st.Overrides, earlier.Overrides)
		return nil
	})
}

// SetOverride replaces the mesh-wide faults for one instance; nil removes the override.
func (s *Store) SetOverride(id string, f *Faults) error {
	if f != nil {
		if err := f.Validate(); err != nil {
			return err
		}
	}
	return s.update(func(st *State) error {
		if !slices.ContainsFunc(st.Instances, func(i Instance) bool { return i.ID == id }) {
			return fmt.Errorf("no instance %q", id)
		}
		if f == nil {
			delete(st.Overrides, id)
		} else {
			st.Overrides[id] = *f
		}
		return nil
	})
}

func (s *Store) update(change func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := change(&s.state); err != nil {
		return err
	}
	s.onChange(s.copy())
	return nil
}

func (s *Store) copy() State {
	c := s.state
	c.Instances = slices.Clone(c.Instances)
	c.Overrides = make(map[string]Faults, len(s.state.Overrides))
	for k, v := range s.state.Overrides {
		c.Overrides[k] = v
	}
	return c
}
