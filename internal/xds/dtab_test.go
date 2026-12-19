package xds

import (
	"regexp"
	"strings"
	"testing"

	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	toMetadata "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/header_to_metadata/v3"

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
	st.Settings.Retries = mesh.Retries{Service: "orders", PerTryTimeoutMs: 100, Max: 1}
	st.Settings.Canary = mesh.Canary{Service: "orders", Percent: 100, Users: "ann"}
	orders := routes(t, snapshot(t, st, 0), outbound).VirtualHosts[1].Routes

	for dtab, want := range map[string]struct {
		status            uint32 // answered by the sidecar
		cluster, instance string
	}{
		"/s/orders => /i/orders-east-1":                                     {0, "orders-v1", "orders-east-1"},
		"/s/orders=>/i/orders-v2-east-10;":                                  {0, "orders-v2", "orders-v2-east-10"},
		"/s/inventory => /i/inventory-east-1 ; /s/orders=>/i/orders-west-1": {0, "orders-v1", "orders-west-1"},
		"/s/orders => /i/orders-v2-west-1 ; /s/inventory => /i/nope":        {0, "orders-v2", "orders-v2-west-1"},
		// No endpoint has this label in this cluster, so the load balancer finds none.
		"/s/orders => /i/orders-v3":                                    {0, "orders-v1", "orders-v3"},
		"/s/orders => /i/inventory-east-1":                             {0, "orders-v1", "inventory-east-1"},
		"/s/orders => /i/orders-east-1; /s/orders => /i/orders-west-1": {status: 400},
		"/s/order => /i/orders-east-1":                                 {status: 400},
		"/s/frontend => /i/frontend-east-1":                            {status: 400},
		"orders-east-1":                                                {status: 400},
		"/s/orders => /i/orders-east-1, /s/inventory => /i/x":          {status: 400},
	} {
		r := first(t, orders, dtab)
		if got := r.GetDirectResponse().GetStatus(); got != want.status {
			t.Errorf("%q: answered with %d, want %d", dtab, got, want.status)
		}
		if want.status != 0 {
			continue
		}
		var c toMetadata.Config
		if err := r.TypedPerFilterConfig[toMetadataFilter].UnmarshalTo(&c); err != nil {
			t.Fatal(err)
		}
		rewrite := c.RequestRules[0].OnHeaderPresent.RegexValueRewrite
		to := strings.ReplaceAll(rewrite.Substitution, `\`, "$")
		instance := regexp.MustCompile(rewrite.Pattern.Regex).ReplaceAllString(dtab, to)
		if a := r.GetRoute(); a.GetCluster() != want.cluster || instance != want.instance || a.RetryPolicy == nil {
			t.Errorf("%q: instance %q, %v", dtab, instance, a)
		}
	}

	for _, dtab := range []string{"", " ", "/s/inventory => /i/inventory-east-1"} {
		if a := first(t, orders, dtab).GetRoute(); a.GetWeightedClusters() == nil {
			t.Errorf("%q does not use the normal route: %v", dtab, a)
		}
	}
}
