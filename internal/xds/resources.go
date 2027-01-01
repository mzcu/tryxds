package xds

import (
	"fmt"
	"strings"
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	mutationrules "github.com/envoyproxy/go-control-plane/envoy/config/common/mutation_rules/v3"
	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpoint "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	listener "github.com/envoyproxy/go-control-plane/envoy/config/listener/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	commonfault "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/common/fault/v3"
	fault "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/fault/v3"
	mutation "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/header_mutation/v3"
	toMetadata "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/header_to_metadata/v3"
	router "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/router/v3"
	hcm "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	lbcommon "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/common/v3"
	leastrequest "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/least_request/v3"
	random "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/random/v3"
	ringhash "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/ring_hash/v3"
	roundrobin "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/round_robin/v3"
	subset "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/subset/v3"
	previoushosts "github.com/envoyproxy/go-control-plane/envoy/extensions/retry/host/previous_hosts/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"tryxds/internal/mesh"
)

const (
	inbound        = "inbound"
	outbound       = "outbound"
	localApp       = "local_app"
	faultFilter    = "envoy.filters.http.fault"
	mutationFilter = "envoy.filters.http.header_mutation"
)

// buildSnapshot returns the complete configuration of one sidecar, without versions.
//
// Everything that settings can change lives in the route configurations.
// Envoy applies those to new requests on open connections, whereas a listener
// change would leave open connections on the old settings until they drain.
func buildSnapshot(st mesh.State, self mesh.Instance) (*cache.Snapshot, error) {
	clusters := []types.Resource{staticCluster(localApp, "127.0.0.1", mesh.AppPort)}
	var endpoints []types.Resource
	for _, svc := range mesh.Services {
		for _, version := range mesh.Versions(svc) {
			clusters = append(clusters, serviceCluster(clusterName(svc, version), st.Settings))
			endpoints = append(endpoints, serviceEndpoints(svc, version, st.Instances, self.DC, st.Settings.LoadBalancing.LocalPercent))
		}
	}
	snap, err := cache.NewSnapshot("", map[resource.Type][]types.Resource{
		resource.ClusterType:  clusters,
		resource.EndpointType: endpoints,
		resource.ListenerType: {
			httpListener(inbound, "0.0.0.0", mesh.InboundPort,
				httpFilter(mutationFilter, &mutation.HeaderMutation{}), httpFilter(faultFilter, &fault.HTTPFault{})),
			httpListener(outbound, "127.0.0.1", mesh.OutboundPort, httpFilter(toMetadataFilter, &toMetadata.Config{})),
		},
		resource.RouteType: {
			inboundRoutes(st.Settings, st.FaultsFor(self.ID)),
			outboundRoutes(st.Settings),
		},
	})
	if err != nil {
		return nil, err
	}
	return snap, snap.Consistent()
}

// inboundRoutes sends everything to the local app. The deadline is a stream
// duration limit, which unlike a route timeout also counts injected delay. The route
// timeout is what the router tells the app, unless the caller sent a shorter one.
func inboundRoutes(s mesh.Settings, f mesh.Faults) *route.RouteConfiguration {
	var timeoutMs uint32 // 0 replaces Envoy's 15s default
	if s.PassDeadline {
		timeoutMs = s.DeadlineMs
	}
	return &route.RouteConfiguration{
		Name: inbound,
		VirtualHosts: []*route.VirtualHost{{
			Name:    inbound,
			Domains: []string{"*"},
			Routes: []*route.Route{{
				Match: matchAll(),
				Action: &route.Route_Route{Route: &route.RouteAction{
					ClusterSpecifier: &route.RouteAction_Cluster{Cluster: localApp},
					Timeout:          millis(timeoutMs),
					MaxStreamDuration: &route.RouteAction_MaxStreamDuration{
						MaxStreamDuration: millis(s.DeadlineMs),
					},
				}},
				TypedPerFilterConfig: map[string]*anypb.Any{
					faultFilter:    mustAny(httpFault(f)),
					mutationFilter: mustAny(remainingHeader(s.PassDeadline)),
				},
			}},
		}},
	}
}

// remainingHeader keeps the time left that the caller's sidecar sent, or removes it, so
// that neither the router nor the app go by it. Removing it in the caller's outbound route
// is not enough, because the router adds it again when it retries.
func remainingHeader(keep bool) *mutation.HeaderMutationPerRoute {
	m := &mutation.Mutations{}
	if !keep {
		m.RequestMutations = []*mutationrules.HeaderMutation{{
			Action: &mutationrules.HeaderMutation_Remove{Remove: mesh.RemainingHeader},
		}}
	}
	return &mutation.HeaderMutationPerRoute{Mutations: m}
}

// outboundRoutes picks the destination service by Host header, and then its version.
func outboundRoutes(s mesh.Settings) *route.RouteConfiguration {
	rc := &route.RouteConfiguration{Name: outbound}
	var hash []*route.RouteAction_HashPolicy
	if s.LoadBalancing.Algorithm == mesh.RingHash {
		hash = []*route.RouteAction_HashPolicy{{PolicySpecifier: &route.RouteAction_HashPolicy_Header_{
			Header: &route.RouteAction_HashPolicy_Header{HeaderName: mesh.UserHeader},
		}}}
	}
	action := func(svc string) *route.RouteAction {
		return &route.RouteAction{
			Timeout:     millis(s.DeadlineMs), // for all attempts together; 0 disables
			RetryPolicy: retryPolicy(svc, s.Retries),
			HashPolicy:  hash,
		}
	}
	for _, svc := range mesh.Services {
		routes := dtabErrors() // the first match counts
		if svc != mesh.Services[0] {
			v2, v1 := action(svc), action(svc)
			v2.ClusterSpecifier = &route.RouteAction_Cluster{Cluster: clusterName(svc, mesh.V2)}
			v1.ClusterSpecifier = &route.RouteAction_Cluster{Cluster: clusterName(svc, mesh.V1)}
			routes = append(routes,
				dtabRoute(svc, mesh.IDPrefix(svc, mesh.V2), v2),
				dtabRoute(svc, "", v1)) // also for IDs that don't exist, which then fail
		}
		normal := func() []*route.Route { return versionRoutes(svc, s.Canary, action) }
		routes = append(routes, subsetRoutes(svc, s.Subsets, action, normal)...)
		routes = append(routes, normal()...)
		rc.VirtualHosts = append(rc.VirtualHosts, &route.VirtualHost{
			Name:    svc,
			Domains: []string{svc},
			Routes:  routes,
		})
	}
	return rc
}

// versionRoutes choose the version by the canary settings. The last one matches everything.
func versionRoutes(service string, c mesh.Canary, action func(string) *route.RouteAction) []*route.Route {
	var out []*route.Route
	if c.Service == service && c.Users != "" {
		a := action(service)
		a.ClusterSpecifier = &route.RouteAction_Cluster{Cluster: clusterName(service, mesh.V2)}
		out = append(out, &route.Route{Match: canaryUsers(c.Users), Action: &route.Route_Route{Route: a}})
	}
	a := action(service)
	sendTo(a, service, c)
	return append(out, &route.Route{Match: matchAll(), Action: &route.Route_Route{Route: a}})
}

// canaryUsers matches requests of the users that always get V2.
func canaryUsers(users string) *route.RouteMatch {
	return matchHeader(mesh.UserHeader, strings.ReplaceAll(users, ",", "|"))
}

// sendTo makes a route use the canary settings for a service that has them.
func sendTo(action *route.RouteAction, service string, c mesh.Canary) {
	v1, v2 := clusterName(service, mesh.V1), clusterName(service, mesh.V2)
	switch {
	case c.Service != service:
		action.ClusterSpecifier = &route.RouteAction_Cluster{Cluster: v1}
	case c.Mirror:
		action.ClusterSpecifier = &route.RouteAction_Cluster{Cluster: v1}
		action.RequestMirrorPolicies = []*route.RouteAction_RequestMirrorPolicy{{
			Cluster:         v2,
			RuntimeFraction: &core.RuntimeFractionalPercent{DefaultValue: percent(c.Percent)},
		}}
	default:
		// Both are listed even at 0 and 100, so that a step changes only the weights.
		action.ClusterSpecifier = &route.RouteAction_WeightedClusters{WeightedClusters: &route.WeightedCluster{
			Clusters: []*route.WeightedCluster_ClusterWeight{
				{Name: v1, Weight: wrapperspb.UInt32(100 - c.Percent)},
				{Name: v2, Weight: wrapperspb.UInt32(c.Percent)},
			},
		}}
		if c.SwitchOnRetry && action.RetryPolicy != nil {
			action.RetryPolicy.RefreshClusterOnRetry = true
		}
	}
}

func clusterName(service, version string) string {
	return service + "-" + version
}

// retryPolicy returns nil for services without retries.
func retryPolicy(service string, r mesh.Retries) *route.RetryPolicy {
	if r.Service != service {
		return nil
	}
	p := &route.RetryPolicy{
		RetryOn:    "5xx", // includes timed out attempts
		NumRetries: wrapperspb.UInt32(r.Max),
		RetryHostPredicate: []*route.RetryPolicy_RetryHostPredicate{{
			Name: "envoy.retry_host_predicates.previous_hosts",
			ConfigType: &route.RetryPolicy_RetryHostPredicate_TypedConfig{
				TypedConfig: mustAny(&previoushosts.PreviousHostsPredicate{}),
			},
		}},
		// How often to pick again when the choice is an instance already tried. Best
		// of 2 needs many picks to get past an idle one. Full scan can't: it picks
		// the same least busy instance every time.
		HostSelectionRetryMaxAttempts: 20,
	}
	if r.PerTryTimeoutMs > 0 {
		p.PerTryTimeout = millis(r.PerTryTimeoutMs)
	}
	return p
}

func httpFault(f mesh.Faults) *fault.HTTPFault {
	out := &fault.HTTPFault{}
	if f.DelayMs > 0 && f.DelayPercent > 0 {
		out.Delay = &commonfault.FaultDelay{
			FaultDelaySecifier: &commonfault.FaultDelay_FixedDelay{FixedDelay: millis(f.DelayMs)},
			Percentage:         percent(f.DelayPercent),
		}
	}
	if f.AbortPercent > 0 {
		out.Abort = &fault.FaultAbort{
			ErrorType:  &fault.FaultAbort_HttpStatus{HttpStatus: f.AbortStatus},
			Percentage: percent(f.AbortPercent),
		}
	}
	return out
}

func httpListener(name, addr string, port uint32, filters ...*hcm.HttpFilter) *listener.Listener {
	manager := &hcm.HttpConnectionManager{
		StatPrefix: name,
		RouteSpecifier: &hcm.HttpConnectionManager_Rds{Rds: &hcm.Rds{
			RouteConfigName: name,
			ConfigSource:    adsSource(),
		}},
		// Go by the time left that the caller's sidecar sent, if any.
		HttpFilters: append(filters, httpFilter("envoy.filters.http.router", &router.Router{RespectExpectedRqTimeout: true})),
		// Otherwise Envoy removes the headers about timeouts, as it would take all requests
		// for ones from outside the mesh.
		UseRemoteAddress:      wrapperspb.Bool(true),
		SkipXffAppend:         true,
		InternalAddressConfig: &hcm.HttpConnectionManager_InternalAddressConfig{CidrRanges: privateAddresses()},
	}
	return &listener.Listener{
		Name:    name,
		Address: address(addr, port),
		FilterChains: []*listener.FilterChain{{Filters: []*listener.Filter{{
			Name:       "envoy.filters.network.http_connection_manager",
			ConfigType: &listener.Filter_TypedConfig{TypedConfig: mustAny(manager)},
		}}}},
	}
}

func privateAddresses() []*core.CidrRange {
	cidr := func(addr string, bits uint32) *core.CidrRange {
		return &core.CidrRange{AddressPrefix: addr, PrefixLen: wrapperspb.UInt32(bits)}
	}
	return []*core.CidrRange{cidr("127.0.0.0", 8), cidr("10.0.0.0", 8), cidr("172.16.0.0", 12), cidr("192.168.0.0", 16)}
}

func httpFilter(name string, config proto.Message) *hcm.HttpFilter {
	return &hcm.HttpFilter{Name: name, ConfigType: &hcm.HttpFilter_TypedConfig{TypedConfig: mustAny(config)}}
}

func serviceCluster(name string, s mesh.Settings) *cluster.Cluster {
	eds := adsSource()
	// When clusters change twice in quick succession, the endpoints sent again for them can
	// arrive too early (see setVersions). Envoy then uses those it already has, but only
	// after this time, which is 15s by default.
	eds.InitialFetchTimeout = durationpb.New(time.Second)
	c := &cluster.Cluster{
		Name:                 name,
		ConnectTimeout:       durationpb.New(time.Second),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: cluster.Cluster_EDS},
		EdsClusterConfig:     &cluster.Cluster_EdsClusterConfig{EdsConfig: eds},
		LoadBalancingPolicy:  chosenInstanceOr(loadBalancingPolicy(s.LoadBalancing), subsetSelectors(s.Subsets)),
		// Otherwise a chosen instance would still get requests after its ejection: it is the
		// only one that can be used, and Envoy ignores health when too few are healthy.
		CommonLbConfig: &cluster.Cluster_CommonLbConfig{HealthyPanicThreshold: &typev3.Percent{Value: 0}},
		CircuitBreakers: &cluster.CircuitBreakers{Thresholds: []*cluster.CircuitBreakers_Thresholds{{
			MaxRequests: wrapperspb.UInt32(s.Limits.Requests),
			MaxRetries:  wrapperspb.UInt32(s.Limits.Retries),
			RetryBudget: retryBudget(s.Limits.RetryBudgetPercent),
		}}},
	}
	if s.Ejection.Failures > 0 {
		c.OutlierDetection = &cluster.OutlierDetection{
			Consecutive_5Xx:  wrapperspb.UInt32(s.Ejection.Failures), // includes attempts that timed out
			BaseEjectionTime: durationpb.New(time.Duration(s.Ejection.Seconds) * time.Second),
			Interval:         durationpb.New(time.Second), // how often to look for ejections that are over
			// Envoy's default of 10% would never eject one of two instances.
			MaxEjectionPercent: wrapperspb.UInt32(50),
			// Off, so that only failures in a row count.
			EnforcingSuccessRate: wrapperspb.UInt32(0),
		}
	}
	return c
}

// retryBudget returns nil for 0, which leaves the fixed limit in effect.
func retryBudget(percent uint32) *cluster.CircuitBreakers_Thresholds_RetryBudget {
	if percent == 0 {
		return nil
	}
	return &cluster.CircuitBreakers_Thresholds_RetryBudget{
		BudgetPercent: &typev3.Percent{Value: float64(percent)},
		// Envoy's default of 3 is more than the budget of a sidecar with as little traffic
		// as here, so the percentage would never matter.
		MinRetryConcurrency: wrapperspb.UInt32(1),
	}
}

// chosenInstanceOr applies the policy to all endpoints, unless the request's metadata
// chooses an instance, see dtab.go, or the route chooses a subset, see subsets.go.
func chosenInstanceOr(policy *cluster.LoadBalancingPolicy, subsets []*subset.Subset_LbSubsetSelector) *cluster.LoadBalancingPolicy {
	return onePolicy("subset", &subset.Subset{
		FallbackPolicy: subset.Subset_ANY_ENDPOINT,
		SubsetSelectors: append([]*subset.Subset_LbSubsetSelector{{
			Keys:           []string{instanceLabel},
			FallbackPolicy: subset.Subset_LbSubsetSelector_NO_FALLBACK,
		}}, subsets...),
		MetadataFallbackPolicy: subset.Subset_FALLBACK_LIST, // see lbLabelsOrAny
		LocalityWeightAware:    true,                        // or the weights for the local share are ignored
		SubsetLbPolicy:         policy,
	})
}

func onePolicy(name string, config proto.Message) *cluster.LoadBalancingPolicy {
	return &cluster.LoadBalancingPolicy{Policies: []*cluster.LoadBalancingPolicy_Policy{{
		TypedExtensionConfig: &core.TypedExtensionConfig{
			Name: "envoy.load_balancing_policies." + name, TypedConfig: mustAny(config),
		},
	}}}
}

func loadBalancingPolicy(lb mesh.LoadBalancing) *cluster.LoadBalancingPolicy {
	var locality *lbcommon.LocalityLbConfig
	if usesWeights(lb.LocalPercent) {
		locality = &lbcommon.LocalityLbConfig{LocalityConfigSpecifier: &lbcommon.LocalityLbConfig_LocalityWeightedLbConfig_{
			LocalityWeightedLbConfig: &lbcommon.LocalityLbConfig_LocalityWeightedLbConfig{},
		}}
	}
	var slowStart *lbcommon.SlowStartConfig
	if lb.WarmUpSeconds > 0 {
		slowStart = &lbcommon.SlowStartConfig{
			SlowStartWindow: durationpb.New(time.Duration(lb.WarmUpSeconds) * time.Second),
		}
	}

	var name string
	var config proto.Message
	switch lb.Algorithm {
	case mesh.Random:
		name, config = "random", &random.Random{LocalityLbConfig: locality}
	case mesh.RingHash:
		name, config = "ring_hash", &ringhash.RingHash{LocalityWeightedLbConfig: locality.GetLocalityWeightedLbConfig()}
	case mesh.LeastRequest, mesh.LeastRequestFullScan:
		method := leastrequest.LeastRequest_N_CHOICES
		if lb.Algorithm == mesh.LeastRequestFullScan {
			method = leastrequest.LeastRequest_FULL_SCAN
		}
		name, config = "least_request", &leastrequest.LeastRequest{
			SelectionMethod: method, LocalityLbConfig: locality, SlowStartConfig: slowStart,
		}
	default:
		name, config = "round_robin", &roundrobin.RoundRobin{LocalityLbConfig: locality, SlowStartConfig: slowStart}
	}
	return onePolicy(name, config)
}

// usesWeights reports whether the local share is set by weights. A share of 100 is
// done with priorities instead, as a weight of 0 would rule out failing over.
func usesWeights(localPercent uint32) bool {
	return localPercent > 0 && localPercent < 100
}

func staticCluster(name, addr string, port uint32) *cluster.Cluster {
	return &cluster.Cluster{
		Name:                 name,
		ConnectTimeout:       durationpb.New(time.Second),
		ClusterDiscoveryType: &cluster.Cluster_Type{Type: cluster.Cluster_STATIC},
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: name,
			Endpoints:   []*endpoint.LocalityLbEndpoints{{LbEndpoints: []*endpoint.LbEndpoint{lbEndpoint(addr, port)}}},
		},
	}
}

// serviceEndpoints groups the ready instances of one version of a service by
// datacenter, as seen by a caller in callerDC. Without a local share the groups have equal priority and no
// weights, so all instances are treated alike.
func serviceEndpoints(service, version string, instances []mesh.Instance, callerDC string, localPercent uint32) *endpoint.ClusterLoadAssignment {
	out := &endpoint.ClusterLoadAssignment{ClusterName: clusterName(service, version)}
	for _, dc := range mesh.Datacenters {
		group := &endpoint.LocalityLbEndpoints{Locality: &core.Locality{Region: dc}}
		for _, i := range instances {
			if i.Service == service && i.Version == version && i.DC == dc && i.Status == mesh.Ready {
				e := lbEndpoint(i.IP, mesh.InboundPort)
				labels := i.AllProperties()
				labels[instanceLabel] = i.ID
				labels[mesh.PropertyLocation] = mesh.Remote
				if dc == callerDC {
					labels[mesh.PropertyLocation] = mesh.Local
				}
				e.Metadata = lbLabels(labels)
				group.LbEndpoints = append(group.LbEndpoints, e)
			}
		}
		if usesWeights(localPercent) {
			weight := 100 - localPercent
			if dc == callerDC {
				// Shared out as if each of the others had its own equal part of the rest.
				weight = localPercent * uint32(len(mesh.Datacenters)-1)
			}
			group.LoadBalancingWeight = wrapperspb.UInt32(weight)
		}
		if localPercent == 100 && dc != callerDC {
			group.Priority = 1
		}
		out.Endpoints = append(out.Endpoints, group)
	}
	return out
}

func lbEndpoint(addr string, port uint32) *endpoint.LbEndpoint {
	return &endpoint.LbEndpoint{HostIdentifier: &endpoint.LbEndpoint_Endpoint{
		Endpoint: &endpoint.Endpoint{Address: address(addr, port)},
	}}
}

func address(addr string, port uint32) *core.Address {
	return &core.Address{Address: &core.Address_SocketAddress{SocketAddress: &core.SocketAddress{
		Address:       addr,
		PortSpecifier: &core.SocketAddress_PortValue{PortValue: port},
	}}}
}

func adsSource() *core.ConfigSource {
	return &core.ConfigSource{
		ResourceApiVersion:    core.ApiVersion_V3,
		ConfigSourceSpecifier: &core.ConfigSource_Ads{Ads: &core.AggregatedConfigSource{}},
	}
}

func matchAll() *route.RouteMatch {
	return &route.RouteMatch{PathSpecifier: &route.RouteMatch_Prefix{Prefix: "/"}}
}

func percent(n uint32) *typev3.FractionalPercent {
	return &typev3.FractionalPercent{Numerator: n, Denominator: typev3.FractionalPercent_HUNDRED}
}

func millis(n uint32) *durationpb.Duration {
	return durationpb.New(time.Duration(n) * time.Millisecond)
}

func mustAny(m proto.Message) *anypb.Any {
	a := &anypb.Any{}
	// Deterministic, because versions are assigned by comparing content.
	err := anypb.MarshalFrom(a, m, proto.MarshalOptions{Deterministic: true})
	if err != nil {
		panic(fmt.Sprintf("marshal %T: %v", m, err)) // only for invalid UTF-8 in our own constants
	}
	return a
}
