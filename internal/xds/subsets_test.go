package xds

import (
	"slices"
	"testing"

	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	subset "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/subset/v3"

	"tryxds/internal/mesh"
)

// subsetRoutesFor leaves out the routes for the dtab header.
func subsetRoutesFor(t *testing.T, s mesh.Subsets, c mesh.Canary) []*route.Route {
	t.Helper()
	st := testState()
	st.Settings.Subsets, st.Settings.Canary = s, c
	if err := st.Settings.Validate(); err != nil {
		t.Fatal(err)
	}
	orders := routes(t, snapshot(t, st, 0), outbound).VirtualHosts[1].Routes
	return slices.DeleteFunc(orders, func(r *route.Route) bool {
		return len(r.Match.Headers) > 0 && r.Match.Headers[0].Name == mesh.DtabHeader
	})
}

func label(r *route.Route, name string) string {
	return r.GetRoute().MetadataMatch.GetFilterMetadata()[lbMetadata].GetFields()[name].GetStringValue()
}

func TestSubsetRules(t *testing.T) {
	r := subsetRoutesFor(t, mesh.Subsets{Rules: []mesh.SubsetRule{
		{Service: "orders", Properties: "disk=ssd,dc=east", Headers: "x-tier=gold", Percent: 100},
		{Service: "orders", Properties: "version=v2", Percent: 100},
		{Service: "inventory", Properties: "dc=west", Percent: 100},
	}}, mesh.Canary{})
	if len(r) != 3 {
		t.Fatalf("%d routes: %v", len(r), r)
	}
	if h := r[0].Match.Headers; len(h) != 1 || h[0].Name != "x-tier" || h[0].GetStringMatch().GetExact() != "gold" ||
		label(r[0], "disk") != "ssd" || label(r[0], "dc") != "east" || r[0].GetRoute().GetCluster() != "orders-v1" {
		t.Errorf("by header: %v", r[0])
	}
	// The version is the cluster, and no label.
	if r[1].GetRoute().GetCluster() != "orders-v2" || r[1].GetRoute().MetadataMatch != nil {
		t.Errorf("by version: %v", r[1])
	}
	if r[2].GetRoute().MetadataMatch != nil || len(r[2].Match.Headers) != 0 {
		t.Errorf("others: %v", r[2])
	}
}

func TestSubsetRulesKeepCanary(t *testing.T) {
	r := subsetRoutesFor(t, mesh.Subsets{Rules: []mesh.SubsetRule{{Service: "orders", Properties: "dc=east", Headers: "x-tier=gold", Percent: 100}}},
		mesh.Canary{Service: "orders", Percent: 10, Users: "ann"})
	if len(r) != 4 {
		t.Fatalf("%d routes: %v", len(r), r)
	}
	if h := r[0].Match.Headers; len(h) != 2 || label(r[0], "dc") != "east" || r[0].GetRoute().GetCluster() != "orders-v2" {
		t.Errorf("canary users: %v", r[0])
	}
	if label(r[1], "dc") != "east" || r[1].GetRoute().GetWeightedClusters() == nil {
		t.Errorf("weights: %v", r[1])
	}
}

func TestSubsetSelectors(t *testing.T) {
	got := subsetSelectors(mesh.Subsets{Rules: []mesh.SubsetRule{
		{Properties: "dc=east,disk=ssd"}, {Properties: "disk=hdd,dc=west"}, {Properties: "dc=west,version=v2"}, {Properties: "version=v2"},
	}})
	if len(got) != 2 || !slices.Equal(got[0].Keys, []string{"dc"}) || !slices.Equal(got[1].Keys, []string{"dc", "disk"}) ||
		got[0].FallbackPolicy != subset.Subset_LbSubsetSelector_NO_FALLBACK {
		t.Errorf("selectors: %v", got)
	}
}

func TestEndpointsHaveProperties(t *testing.T) {
	i := testState().Instances[0]
	i.Properties = "disk=ssd"
	e := serviceEndpoints("orders", "v1", []mesh.Instance{i}, "east", 0).Endpoints[0].LbEndpoints[0]
	got := e.Metadata.FilterMetadata[lbMetadata].AsMap()
	if got["disk"] != "ssd" || got["dc"] != "east" || got["location"] != "local" || got["instance"] != "orders-east-1" || got[instanceLabel] != "orders-east-1" {
		t.Errorf("labels: %v", got)
	}
}

func TestSubsetFallbackTriesWithoutLabels(t *testing.T) {
	r := subsetRoutesFor(t, mesh.Subsets{Fallback: true, Rules: []mesh.SubsetRule{{Service: "orders", Properties: "disk=ssd", Percent: 100}}}, mesh.Canary{})
	list := r[0].GetRoute().MetadataMatch.FilterMetadata[lbMetadata].Fields["fallback_list"].GetListValue().Values
	if len(list) != 2 || list[0].GetStructValue().AsMap()["disk"] != "ssd" || len(list[1].GetStructValue().Fields) != 0 {
		t.Errorf("%v", list)
	}
}

func TestSubsetShares(t *testing.T) {
	r := subsetRoutesFor(t, mesh.Subsets{Rules: []mesh.SubsetRule{
		{Service: "orders", Properties: "location=remote", Percent: 5},
		{Service: "orders", Properties: "disk=ssd", Percent: 10},
		{Service: "orders", Properties: "disk=hdd", Headers: "x-tier=gold", Percent: 20},
		{Service: "orders", Properties: "location=local", Percent: 100},
	}}, mesh.Canary{})
	for n, want := range []uint32{5, 15, 35, 0} {
		if got := r[n].Match.RuntimeFraction.GetDefaultValue().GetNumerator(); got != want*10_000 {
			t.Errorf("rule %d: %d, want %d", n, got, want)
		}
	}
}
