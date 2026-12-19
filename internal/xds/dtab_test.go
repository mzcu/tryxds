package xds

import (
	"regexp"
	"testing"

	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	lua "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"

	"tryxds/internal/mesh"
)

// first returns the route that Envoy would use for a header value.
func first(t *testing.T, routes []*route.Route, dtab string) *route.Route {
	t.Helper()
	for _, r := range routes {
		matches := true
		for _, h := range r.Match.Headers {
			if h.Name != mesh.DtabHeader || dtab == "" { // a missing header never matches
				matches = false
				continue
			}
			re := regexp.MustCompile(`^(?:` + h.GetStringMatch().GetSafeRegex().Regex + `)$`)
			matches = matches && re.MatchString(dtab) != h.InvertMatch
		}
		if matches {
			return r
		}
	}
	t.Fatalf("no route for %q", dtab)
	return nil
}

func TestDtabRoutes(t *testing.T) {
	st := testState()
	st.Instances = append(st.Instances,
		mesh.Instance{ID: "orders-east-10", Service: "orders", Version: "v2", DC: "east", IP: "10.0.0.10", Status: mesh.Ready},
		mesh.Instance{ID: "orders-east-3", Service: "orders", Version: "v1", DC: "east", IP: "10.0.0.11", Status: mesh.Stopping})
	st.Settings.Retries = mesh.Retries{Service: "orders", PerTryTimeoutMs: 100, Max: 1}
	st.Settings.Canary = mesh.Canary{Service: "orders", Percent: 100, Users: "ann"}
	orders := routes(t, snapshot(t, st, 0), outbound).VirtualHosts[1].Routes

	for dtab, want := range map[string]struct {
		status        uint32 // answered by the sidecar
		cluster, host string
	}{
		"/s/orders => /i/orders-east-1":                                     {0, "orders-v1", "10.0.0.1:15006"},
		"/s/orders=>/i/orders-east-10;":                                     {0, "orders-v2", "10.0.0.10:15006"},
		"/s/inventory => /i/inventory-east-1 ; /s/orders=>/i/orders-west-1": {0, "orders-v1", "10.0.0.2:15006"},
		"/s/orders => /i/orders-west-1; /s/inventory => /i/nope":            {0, "orders-v1", "10.0.0.2:15006"},
		"/s/orders => /i/orders-east-3":                                     {status: 503}, // stopping
		"/s/orders => /i/orders-east":                                       {status: 503},
		"/s/orders => /i/inventory-east-1":                                  {status: 503}, // another service's
		"/s/orders => /i/orders-east-1; /s/orders => /i/orders-west-1":      {status: 400},
		"/s/order => /i/orders-east-1":                                      {status: 400},
		"/s/frontend => /i/frontend-east-1":                                 {status: 400},
		"orders-east-1":                                                     {status: 400},
		"/s/orders => /i/orders-east-1, /s/inventory => /i/x":               {status: 400},
	} {
		r := first(t, orders, dtab)
		if got := r.GetDirectResponse().GetStatus(); got != want.status {
			t.Errorf("%q: answered with %d, want %d", dtab, got, want.status)
		}
		if want.status != 0 {
			continue
		}
		var c lua.LuaPerRoute
		if err := r.TypedPerFilterConfig[dtabFilter].UnmarshalTo(&c); err != nil {
			t.Fatal(err)
		}
		a := r.GetRoute()
		if a.GetCluster() != want.cluster || c.FilterContext.AsMap()["host"] != want.host || a.RetryPolicy != nil {
			t.Errorf("%q: %v, host %v", dtab, a, c.FilterContext)
		}
	}

	for _, dtab := range []string{"", " ", "/s/inventory => /i/inventory-east-1"} {
		if a := first(t, orders, dtab).GetRoute(); a.GetWeightedClusters() == nil {
			t.Errorf("%q does not use the normal route: %v", dtab, a)
		}
	}
}
