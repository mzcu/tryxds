package xds

import (
	"slices"
	"testing"

	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	fault "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/fault/v3"
	mutation "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/header_mutation/v3"
	leastrequest "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/least_request/v3"
	random "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/random/v3"
	ringhash "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/ring_hash/v3"
	roundrobin "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/round_robin/v3"
	subset "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/subset/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"google.golang.org/protobuf/proto"

	"tryxds/internal/mesh"
)

func testState() mesh.State {
	settings := mesh.DefaultSettings()
	settings.DeadlineMs = 250
	settings.Faults.AbortPercent = 10
	return mesh.State{
		Settings: settings,
		Instances: []mesh.Instance{
			{ID: "orders-east-1", Service: "orders", Version: "v1", DC: "east", IP: "10.0.0.1", Status: mesh.Ready},
			{ID: "orders-west-1", Service: "orders", Version: "v1", DC: "west", IP: "10.0.0.2", Status: mesh.Ready},
		},
		Overrides: map[string]mesh.Faults{
			"orders-west-1": {AbortStatus: 500, DelayMs: 400, DelayPercent: 100},
		},
	}
}

func snapshot(t *testing.T, st mesh.State, i int) *cache.Snapshot {
	t.Helper()
	s, err := buildSnapshot(st, st.Instances[i])
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func routes(t *testing.T, s *cache.Snapshot, name string) *route.RouteConfiguration {
	t.Helper()
	rc, ok := s.GetResources(resource.RouteType)[name].(*route.RouteConfiguration)
	if !ok {
		t.Fatalf("no route configuration %q", name)
	}
	if err := rc.ValidateAll(); err != nil {
		t.Fatal(err)
	}
	return rc
}

func inboundFault(t *testing.T, s *cache.Snapshot) *fault.HTTPFault {
	t.Helper()
	f := &fault.HTTPFault{}
	r := routes(t, s, inbound).VirtualHosts[0].Routes[0]
	if err := r.TypedPerFilterConfig[faultFilter].UnmarshalTo(f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFaultsUseMeshSettingsUnlessOverridden(t *testing.T) {
	st := testState()

	f := inboundFault(t, snapshot(t, st, 0))
	if f.Delay != nil || f.Abort.GetHttpStatus() != 503 || f.Abort.Percentage.Numerator != 10 {
		t.Errorf("mesh-wide faults not applied: %v", f)
	}

	f = inboundFault(t, snapshot(t, st, 1))
	if f.Abort != nil || f.Delay.GetFixedDelay().AsDuration().Milliseconds() != 400 {
		t.Errorf("override not applied: %v", f)
	}
}

func TestDeadlineAppliesInBothDirections(t *testing.T) {
	st := testState()
	for _, want := range []uint32{250, 0} {
		st.Settings.DeadlineMs = want
		s := snapshot(t, st, 0)

		in := routes(t, s, inbound).VirtualHosts[0].Routes[0].GetRoute()
		if got := in.MaxStreamDuration.MaxStreamDuration.AsDuration().Milliseconds(); got != int64(want) {
			t.Errorf("inbound deadline = %dms, want %d", got, want)
		}
		if in.Timeout == nil || in.Timeout.AsDuration() != 0 {
			t.Errorf("inbound route timeout = %v, want explicit 0", in.Timeout)
		}
		for _, vh := range routes(t, s, outbound).VirtualHosts {
			// nil would mean Envoy's 15s default
			for _, r := range vh.Routes {
				if r.GetRoute() == nil {
					continue // answered by the sidecar
				}
				timeout := r.GetRoute().Timeout
				if timeout == nil || timeout.AsDuration().Milliseconds() != int64(want) {
					t.Errorf("timeout for %s = %v, want %dms", vh.Name, timeout, want)
				}
			}
		}
	}
}

func TestDeadlineIsPassedOnOnlyIfAsked(t *testing.T) {
	st := testState()
	for _, pass := range []bool{false, true} {
		st.Settings.PassDeadline = pass
		s := snapshot(t, st, 0)
		want := int64(0)
		if pass {
			want = 250
		}
		r := routes(t, s, inbound).VirtualHosts[0].Routes[0]
		m := &mutation.HeaderMutationPerRoute{}
		if err := r.TypedPerFilterConfig[mutationFilter].UnmarshalTo(m); err != nil {
			t.Fatal(err)
		}
		if removed := len(m.Mutations.RequestMutations) == 1; removed == pass {
			t.Errorf("pass %v: header removed = %v", pass, removed)
		}
		in := r.GetRoute()
		if got := in.Timeout.AsDuration().Milliseconds(); got != want {
			t.Errorf("pass %v: timeout told to the app = %d, want %d", pass, got, want)
		}
	}
}

func TestRetriesApplyToOneService(t *testing.T) {
	st := testState()
	st.Settings.Retries = mesh.Retries{Service: "inventory", PerTryTimeoutMs: 100, Max: 2}
	for _, vh := range routes(t, snapshot(t, st, 0), outbound).VirtualHosts {
		p := first(t, vh.Routes, "").GetRoute().RetryPolicy
		if vh.Name != "inventory" {
			if p != nil {
				t.Errorf("%s has retries", vh.Name)
			}
			continue
		}
		if p.GetNumRetries().GetValue() != 2 || p.PerTryTimeout.AsDuration().Milliseconds() != 100 {
			t.Errorf("inventory: %v", p)
		}
	}
}

func TestCanaryRoutes(t *testing.T) {
	routesFor := func(c mesh.Canary) []*route.Route {
		t.Helper()
		st := testState()
		st.Settings.Canary = c
		st.Settings.Retries = mesh.Retries{Service: "orders", Max: 1}
		if err := st.Settings.Validate(); err != nil {
			t.Fatal(err)
		}
		hosts := routes(t, snapshot(t, st, 0), outbound).VirtualHosts
		if got := first(t, hosts[2].Routes, "").GetRoute().GetCluster(); got != "inventory-v1" {
			t.Errorf("%+v: inventory goes to %q", c, got)
		}
		skip := slices.IndexFunc(hosts[1].Routes, func(r *route.Route) bool {
			return len(r.Match.Headers) == 0 || r.Match.Headers[0].Name != mesh.DtabHeader
		})
		return hosts[1].Routes[skip:]
	}

	r := routesFor(mesh.Canary{Percent: 5})
	if len(r) != 1 || r[0].GetRoute().GetCluster() != "orders-v1" {
		t.Errorf("no canary: %v", r)
	}

	r = routesFor(mesh.Canary{Service: "orders", Percent: 5, Users: "ann,bob", SwitchOnRetry: true})
	if len(r) != 2 || r[0].GetRoute().GetCluster() != "orders-v2" ||
		r[0].Match.Headers[0].GetStringMatch().GetSafeRegex().Regex != "ann|bob" {
		t.Fatalf("users: %v", r)
	}
	w := r[1].GetRoute().GetWeightedClusters().Clusters
	if w[0].Name != "orders-v1" || w[0].Weight.Value != 95 || w[1].Name != "orders-v2" || w[1].Weight.Value != 5 {
		t.Errorf("weights: %v", w)
	}
	if !r[1].GetRoute().RetryPolicy.RefreshClusterOnRetry {
		t.Error("retries stay with one version")
	}

	a := routesFor(mesh.Canary{Service: "orders", Percent: 30, Mirror: true})[0].GetRoute()
	if a.GetCluster() != "orders-v1" || a.RequestMirrorPolicies[0].Cluster != "orders-v2" ||
		a.RequestMirrorPolicies[0].RuntimeFraction.DefaultValue.Numerator != 30 {
		t.Errorf("mirror: %v", a)
	}

	for _, c := range []mesh.Canary{{Service: "frontend"}, {Percent: 101}, {Users: "a|.*"}, {Users: "a,"}} {
		if c.Validate() == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func policyOf(t *testing.T, s mesh.Settings) proto.Message {
	t.Helper()
	c := serviceCluster("orders", s)
	if err := c.ValidateAll(); err != nil {
		t.Fatal(err)
	}
	var outer subset.Subset
	if err := c.LoadBalancingPolicy.Policies[0].TypedExtensionConfig.TypedConfig.UnmarshalTo(&outer); err != nil {
		t.Fatal(err)
	}
	config, err := outer.SubsetLbPolicy.Policies[0].TypedExtensionConfig.TypedConfig.UnmarshalNew()
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func TestLoadBalancingPolicy(t *testing.T) {
	s := mesh.DefaultSettings()
	for algorithm, want := range map[mesh.Algorithm]proto.Message{
		mesh.RoundRobin:           &roundrobin.RoundRobin{},
		mesh.Random:               &random.Random{},
		mesh.RingHash:             &ringhash.RingHash{},
		mesh.LeastRequest:         &leastrequest.LeastRequest{},
		mesh.LeastRequestFullScan: &leastrequest.LeastRequest{SelectionMethod: leastrequest.LeastRequest_FULL_SCAN},
	} {
		s.LoadBalancing.Algorithm = algorithm
		if got := policyOf(t, s); !proto.Equal(got, want) {
			t.Errorf("%s: %v", algorithm, got)
		}
		hash := first(t, outboundRoutes(s).VirtualHosts[0].Routes, "").GetRoute().HashPolicy
		if (len(hash) > 0) != (algorithm == mesh.RingHash) {
			t.Errorf("%s: hash policy %v", algorithm, hash)
		}
	}

	s.LoadBalancing = mesh.LoadBalancing{Algorithm: mesh.RoundRobin, LocalPercent: 80, WarmUpSeconds: 20}
	got := policyOf(t, s).(*roundrobin.RoundRobin)
	if got.LocalityLbConfig.GetLocalityWeightedLbConfig() == nil || got.SlowStartConfig.SlowStartWindow.Seconds != 20 {
		t.Errorf("parameters not applied: %v", got)
	}
}

func TestEjectionAndLimits(t *testing.T) {
	s := mesh.DefaultSettings()
	if serviceCluster("orders", s).OutlierDetection != nil {
		t.Error("ejection is on by default")
	}
	s.Ejection = mesh.Ejection{Failures: 3, Seconds: 20}
	s.Limits = mesh.Limits{Requests: 5, Retries: 0}
	c := serviceCluster("orders", s)
	if err := c.ValidateAll(); err != nil {
		t.Fatal(err)
	}
	if o := c.OutlierDetection; o.Consecutive_5Xx.Value != 3 || o.BaseEjectionTime.Seconds != 20 {
		t.Errorf("ejection: %v", o)
	}
	if l := c.CircuitBreakers.Thresholds[0]; l.MaxRequests.Value != 5 || l.MaxRetries == nil || l.MaxRetries.Value != 0 {
		t.Errorf("limits: %v", l)
	}
}

func TestEndpoints(t *testing.T) {
	instances := append(testState().Instances,
		mesh.Instance{Service: "orders", Version: "v1", DC: "east", IP: "10.0.0.3", Status: mesh.Starting},
		mesh.Instance{Service: "orders", Version: "v1", DC: "east", IP: "10.0.0.4", Status: mesh.Stopping},
		mesh.Instance{Service: "orders", Version: "v2", DC: "east", IP: "10.0.0.5", Status: mesh.Ready})
	for _, test := range []struct {
		callerDC          string
		localPercent      uint32
		weights, priority [2]uint32 // of east and west
	}{
		{"east", 0, [2]uint32{0, 0}, [2]uint32{0, 0}},
		{"east", 80, [2]uint32{80, 20}, [2]uint32{0, 0}},
		{"west", 80, [2]uint32{20, 80}, [2]uint32{0, 0}},
		{"west", 100, [2]uint32{0, 0}, [2]uint32{1, 0}},
	} {
		cla := serviceEndpoints("orders", "v1", instances, test.callerDC, test.localPercent)
		if err := cla.ValidateAll(); err != nil {
			t.Fatal(err)
		}
		for n, ip := range []string{"10.0.0.1", "10.0.0.2"} {
			g := cla.Endpoints[n]
			if len(g.LbEndpoints) != 1 || g.LbEndpoints[0].GetEndpoint().Address.GetSocketAddress().Address != ip {
				t.Errorf("%+v: endpoints %v", test, g.LbEndpoints)
			}
			if g.LoadBalancingWeight.GetValue() != test.weights[n] || g.Priority != test.priority[n] {
				t.Errorf("%+v: group %d has weight %d, priority %d", test, n, g.LoadBalancingWeight.GetValue(), g.Priority)
			}
		}
	}
}
