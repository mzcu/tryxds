package xds

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"google.golang.org/protobuf/encoding/protojson"
)

// historySize is how many updates are kept, over all sidecars.
const historySize = 500

// Types lists the configuration types in the order Envoy asks for them.
var Types = []string{"CDS", "EDS", "LDS", "RDS"}

var typeNames = map[string]string{
	resource.ClusterType:  "CDS",
	resource.EndpointType: "EDS",
	resource.ListenerType: "LDS",
	resource.RouteType:    "RDS",
}

type Status string

const (
	Waiting  Status = "waiting" // sent, no answer yet
	Accepted Status = "accepted"
	Rejected Status = "rejected" // the sidecar keeps its previous configuration
)

// Update is one response sent to a sidecar, and the sidecar's answer.
type Update struct {
	ID       int       `json:"id"`
	Sidecar  string    `json:"sidecar"`
	Type     string    `json:"type"`
	Version  string    `json:"version"`
	SentAt   time.Time `json:"sentAt"`
	Status   Status    `json:"status"`
	AnswerMs float64   `json:"answerMs"` // time until the answer
	Error    string    `json:"error"`    // why it was rejected
	Changed  []string  `json:"changed"`  // resources that differ from what the sidecar had

	resources map[string]string // JSON by name
	previous  map[string]string // what the sidecar had before
}

// Resource is one resource in an update. Before or After is empty if the
// resource was added or removed.
type Resource struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// TypeState is where a sidecar stands with one configuration type.
type TypeState struct {
	Latest          Update `json:"latest"`
	AcceptedVersion string `json:"acceptedVersion"` // in use by the sidecar; empty if none yet
}

// Sidecar is the configuration state of one sidecar.
type Sidecar struct {
	Connected bool                 `json:"connected"`
	Types     map[string]TypeState `json:"types"`
}

// typeState is the live form of TypeState.
type typeState struct {
	latest          *Update
	acceptedVersion string
	resources       map[string]string // what the sidecar has: the latest update unless rejected
}

type answerKey struct {
	stream int64
	nonce  string
}

// History records the updates sent to sidecars and what became of them.
type History struct {
	mu       sync.Mutex
	nextID   int
	updates  []*Update // oldest first
	waiting  map[answerKey]*Update
	sidecars map[string]map[string]*typeState // by sidecar, then type
	streams  map[int64]string                 // sidecar by open stream
}

func newHistory() *History {
	return &History{
		waiting:  map[answerKey]*Update{},
		sidecars: map[string]map[string]*typeState{},
		streams:  map[int64]string{},
	}
}

// sent records a response that is about to go out.
func (h *History) sent(stream int64, sidecar string, r *discovery.DiscoveryResponse, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	types := h.sidecars[sidecar]
	if types == nil {
		types = map[string]*typeState{}
		h.sidecars[sidecar] = types
	}
	name := typeName(r.TypeUrl)
	state := types[name]
	if state == nil {
		state = &typeState{}
		types[name] = state
	}

	h.nextID++
	u := &Update{
		ID:        h.nextID,
		Sidecar:   sidecar,
		Type:      name,
		Version:   r.VersionInfo,
		SentAt:    at,
		Status:    Waiting,
		resources: describe(r),
		previous:  state.resources,
	}
	u.Changed = changedNames(u.previous, u.resources)
	state.latest = u
	state.resources = u.resources
	h.waiting[answerKey{stream, r.Nonce}] = u
	h.updates = append(h.updates, u)
	if len(h.updates) > historySize {
		h.updates = slices.Delete(h.updates, 0, len(h.updates)-historySize)
	}
}

// received handles a request, which answers an earlier response if it has that
// response's nonce. It returns the rejected update, if that is the answer.
func (h *History) received(stream int64, r *discovery.DiscoveryRequest, at time.Time) *Update {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.streams[stream] = r.GetNode().GetId()

	// Later requests with the same nonce only change which resources are wanted.
	key := answerKey{stream, r.ResponseNonce}
	u := h.waiting[key]
	if u == nil {
		return nil
	}
	delete(h.waiting, key)
	u.AnswerMs = float64(at.Sub(u.SentAt).Microseconds()) / 1000
	state := h.sidecars[u.Sidecar][u.Type]
	if r.ErrorDetail != nil {
		state.resources = u.previous
		u.Status = Rejected
		u.Error = r.ErrorDetail.Message
		rejected := *u
		return &rejected
	}
	u.Status = Accepted
	state.acceptedVersion = u.Version
	return nil
}

func (h *History) closed(stream int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.streams, stream)
	maps.DeleteFunc(h.waiting, func(k answerKey, _ *Update) bool { return k.stream == stream })
}

// Sidecars returns the configuration state of every sidecar seen so far, by ID.
func (h *History) Sidecars() map[string]Sidecar {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]Sidecar, len(h.sidecars))
	for id, types := range h.sidecars {
		s := Sidecar{Types: make(map[string]TypeState, len(types))}
		for name, state := range types {
			s.Types[name] = TypeState{Latest: *state.latest, AcceptedVersion: state.acceptedVersion}
		}
		out[id] = s
	}
	for _, id := range h.streams {
		if s, ok := out[id]; ok {
			s.Connected = true
			out[id] = s
		}
	}
	return out
}

// Updates returns the recorded updates, newest first.
func (h *History) Updates() []Update {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Update, 0, len(h.updates))
	for _, u := range slices.Backward(h.updates) {
		out = append(out, *u)
	}
	return out
}

// Resources returns the contents of an update, or false if it is no longer kept.
func (h *History) Resources(id int) ([]Resource, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range h.updates {
		if u.ID == id {
			out := []Resource{}
			for _, name := range allNames(u.previous, u.resources) {
				out = append(out, Resource{Name: name, Before: u.previous[name], After: u.resources[name]})
			}
			return out, true
		}
	}
	return nil, false
}

// describe renders the resources of a response as JSON, by name.
func describe(r *discovery.DiscoveryResponse) map[string]string {
	out := make(map[string]string, len(r.Resources))
	for n, packed := range r.Resources {
		name := fmt.Sprintf("#%d", n)
		res, err := packed.UnmarshalNew()
		if err != nil {
			out[name] = err.Error()
			continue
		}
		if known := cache.GetResourceName(res); known != "" {
			name = known
		}
		// Field names as in Envoy's documentation and config dumps.
		raw, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(res)
		if err != nil {
			out[name] = err.Error()
			continue
		}
		// protojson varies its whitespace on purpose, which would show up as changes.
		var text bytes.Buffer
		_ = json.Indent(&text, raw, "", "  ")
		out[name] = text.String()
	}
	return out
}

func changedNames(before, after map[string]string) []string {
	return slices.DeleteFunc(allNames(before, after), func(name string) bool {
		b, inBefore := before[name]
		a, inAfter := after[name]
		return inBefore && inAfter && a == b
	})
}

func allNames(a, b map[string]string) []string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(names)
	return slices.Compact(names)
}

func typeName(url string) string {
	if name, ok := typeNames[url]; ok {
		return name
	}
	return url
}
