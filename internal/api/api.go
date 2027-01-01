// Package api serves the web UI and the JSON API behind it.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"tryxds/internal/incident"
	"tryxds/internal/mesh"
	"tryxds/internal/telemetry"
	"tryxds/internal/traffic"
	"tryxds/internal/xds"
)

type instanceView struct {
	mesh.Instance
	// AllProperties includes the ones every instance has.
	AllProperties map[string]string   `json:"allProperties"`
	Faults        mesh.Faults         `json:"faults"`     // in effect
	Overridden    bool                `json:"overridden"` // faults differ from the mesh-wide ones by choice
	Telemetry     *telemetry.Instance `json:"telemetry"`  // null while unreachable
}

type meshView struct {
	Services    []string            `json:"services"`
	Versions    map[string][]string `json:"versions"` // by service
	Datacenters []string            `json:"datacenters"`
	Settings    mesh.Settings       `json:"settings"`
	Instances   []instanceView      `json:"instances"`
	Edges       []telemetry.Edge    `json:"edges"`
}

// Fleet adds and removes instances.
type Fleet interface {
	Add(service, dc, version string) error
	Remove(id string) error
}

type handler struct {
	fleet     Fleet
	store     *mesh.Store
	incidents *incident.Runner
	collector *telemetry.Collector
	history   *xds.History
}

// xdsView is what the xDS page shows.
type xdsView struct {
	Types    []string               `json:"types"`
	Sidecars map[string]xds.Sidecar `json:"sidecars"`
	Updates  []xds.Update           `json:"updates"` // newest first
}

// New returns the handler for the UI files in uiDir and for:
//
//	GET    /api/mesh                   everything the UI shows
//	PUT    /api/settings               mesh.Settings
//	DELETE /api/settings               back to the defaults, without overrides
//	POST   /api/instances              {service, dc, version}, answered once it gets requests
//	DELETE /api/instances/{id}         answered before its last requests are done
//	PUT    /api/instances/{id}/faults  mesh.Faults, overriding the mesh-wide ones
//	DELETE /api/instances/{id}/faults  back to the mesh-wide ones
//	PUT    /api/instances/{id}/properties  {properties}, such as "tier=gold,rack=a1"
//
// All of these return the resulting mesh. Changes get 409 while an incident is running,
// see package incident:
//
//	GET    /api/incident  incident.View
//	POST   /api/incident  {protection}, starts a run; returns the same
//	DELETE /api/incident  stops it; returns the same
//
// To send a single request through it:
//
//	POST /api/requests  {entry, dtab, headers}, all optional; returns traffic.Answer
//
// The rest is about configuration sent to sidecars:
//
//	GET /api/xds                         state per sidecar, and recent updates
//	GET /api/xds/updates/{id}            resources in an update, before and after
//	GET /api/instances/{id}/config_dump  what the sidecar runs, as Envoy reports it
func New(fleet Fleet, store *mesh.Store, incidents *incident.Runner, collector *telemetry.Collector, history *xds.History, uiDir string) http.Handler {
	h := handler{fleet, store, incidents, collector, history}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServer(http.Dir(uiDir)))
	mux.HandleFunc("GET /api/mesh", h.getMesh)
	mux.HandleFunc("PUT /api/settings", h.change(h.putSettings))
	mux.HandleFunc("DELETE /api/settings", h.change(h.deleteSettings))
	mux.HandleFunc("POST /api/instances", h.change(h.postInstance))
	mux.HandleFunc("DELETE /api/instances/{id}", h.change(h.deleteInstance))
	mux.HandleFunc("PUT /api/instances/{id}/faults", h.change(h.putFaults))
	mux.HandleFunc("DELETE /api/instances/{id}/faults", h.change(h.deleteFaults))
	mux.HandleFunc("PUT /api/instances/{id}/properties", h.change(h.putProperties))
	mux.HandleFunc("GET /api/incident", h.getIncident)
	mux.HandleFunc("POST /api/incident", h.postIncident)
	mux.HandleFunc("DELETE /api/incident", h.deleteIncident)
	mux.HandleFunc("POST /api/requests", h.postRequest)
	mux.HandleFunc("GET /api/xds", h.getXDS)
	mux.HandleFunc("GET /api/xds/updates/{id}", h.getUpdate)
	mux.HandleFunc("GET /api/instances/{id}/config_dump", h.getConfigDump)
	return http.NewCrossOriginProtection().Handler(mux)
}

func (h handler) getMesh(w http.ResponseWriter, _ *http.Request) {
	st := h.store.State()
	byID, edges := h.collector.Snapshot()
	view := meshView{
		Services:    mesh.Services,
		Versions:    map[string][]string{},
		Datacenters: mesh.Datacenters,
		Settings:    st.Settings,
		Instances:   []instanceView{},
		Edges:       edges,
	}
	for _, s := range mesh.Services {
		view.Versions[s] = mesh.Versions(s)
	}
	for _, i := range st.Instances {
		v := instanceView{Instance: i, AllProperties: i.AllProperties(), Faults: st.FaultsFor(i.ID)}
		_, v.Overridden = st.Overrides[i.ID]
		if t, ok := byID[i.ID]; ok {
			v.Telemetry = &t
		}
		view.Instances = append(view.Instances, v)
	}
	writeJSON(w, view)
}

// change wraps handlers that change the mesh, which would spoil a running incident.
func (h handler) change(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.incidents.Busy() {
			http.Error(w, "an incident is running, stop it to change the mesh", http.StatusConflict)
			return
		}
		next(w, r)
	}
}

func (h handler) getIncident(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, h.incidents.View())
}

func (h handler) postIncident(w http.ResponseWriter, r *http.Request) {
	var req struct{ Protection incident.Protection }
	if !decode(w, r, &req) {
		return
	}
	if err := h.incidents.Start(req.Protection); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	h.getIncident(w, r)
}

func (h handler) deleteIncident(w http.ResponseWriter, r *http.Request) {
	h.incidents.Stop()
	h.getIncident(w, r)
}

func (h handler) postRequest(w http.ResponseWriter, r *http.Request) {
	var req struct{ Entry, Dtab, Headers string }
	if !decode(w, r, &req) {
		return
	}
	headers, err := mesh.ParseHeaders(req.Headers)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	answer, err := traffic.Send(r.Context(), h.store.State(), req.Entry, req.Dtab, headers)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, answer)
}

func (h handler) getXDS(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, xdsView{Types: xds.Types, Sidecars: h.history.Sidecars(), Updates: h.history.Updates()})
}

func (h handler) getUpdate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	resources, ok := h.history.Resources(id)
	if !ok {
		http.Error(w, "this update is no longer kept", http.StatusNotFound)
		return
	}
	writeJSON(w, resources)
}

func (h handler) getConfigDump(w http.ResponseWriter, r *http.Request) {
	instances := h.store.State().Instances
	n := slices.IndexFunc(instances, func(i mesh.Instance) bool { return i.ID == r.PathValue("id") })
	if n < 0 {
		http.Error(w, "no such instance", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// Envoy leaves endpoints out unless asked.
	url := fmt.Sprintf("http://%s:%d/config_dump?include_eds", instances[n].IP, mesh.AdminPort)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, "sidecar unreachable: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("content-type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (h handler) putSettings(w http.ResponseWriter, r *http.Request) {
	var s mesh.Settings
	if decode(w, r, &s) {
		h.finish(w, r, h.store.SetSettings(s))
	}
}

func (h handler) deleteSettings(w http.ResponseWriter, r *http.Request) {
	h.store.ResetSettings()
	h.getMesh(w, r)
}

func (h handler) postInstance(w http.ResponseWriter, r *http.Request) {
	var i struct{ Service, DC, Version string }
	if decode(w, r, &i) {
		h.finish(w, r, h.fleet.Add(i.Service, i.DC, i.Version))
	}
}

func (h handler) deleteInstance(w http.ResponseWriter, r *http.Request) {
	h.finish(w, r, h.fleet.Remove(r.PathValue("id")))
}

func (h handler) putFaults(w http.ResponseWriter, r *http.Request) {
	var f mesh.Faults
	if decode(w, r, &f) {
		h.finish(w, r, h.store.SetOverride(r.PathValue("id"), &f))
	}
}

func (h handler) deleteFaults(w http.ResponseWriter, r *http.Request) {
	h.finish(w, r, h.store.SetOverride(r.PathValue("id"), nil))
}

func (h handler) putProperties(w http.ResponseWriter, r *http.Request) {
	var p struct{ Properties string }
	if decode(w, r, &p) {
		h.finish(w, r, h.store.SetProperties(r.PathValue("id"), p.Properties))
	}
}

func (h handler) finish(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.getMesh(w, r)
}

func decode(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}
