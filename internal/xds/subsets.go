package xds

import (
	"maps"
	"slices"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	subset "github.com/envoyproxy/go-control-plane/envoy/extensions/load_balancing_policies/subset/v3"
	matcher "github.com/envoyproxy/go-control-plane/envoy/type/matcher/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"tryxds/internal/mesh"
)

// Endpoints are labelled with their instance's properties. The route for a subset rule
// names the labels an endpoint must have, and the load balancer then considers only those.
// It can only do that for combinations of label names it was told in advance.

// subsetRoutes returns the routes for the rules of one service. They choose the version
// like the normal routes, unless the rule does.
func subsetRoutes(service string, subsets mesh.Subsets, action func(string) *route.RouteAction, normal func() []*route.Route) []*route.Route {
	var out []*route.Route
	for n, r := range subsets.Rules {
		if r.Service != service {
			continue
		}
		share := shareUpTo(subsets.Rules[:n], r)
		version, labels := ruleLabels(r)
		routes := normal()
		if version != "" {
			a := action(service)
			a.ClusterSpecifier = &route.RouteAction_Cluster{Cluster: clusterName(service, version)}
			routes = []*route.Route{{Match: matchAll(), Action: &route.Route_Route{Route: a}}}
		}
		for _, rt := range routes {
			rt.Match.Headers = append(rt.Match.Headers, ruleHeaders(r)...)
			if r.Percent < 100 {
				rt.Match.RuntimeFraction = &core.RuntimeFractionalPercent{DefaultValue: &typev3.FractionalPercent{
					// Canary weights and mirroring use the last two digits of the same number. In
					// millionths, this uses the ones before, so that one does not depend on the other.
					Numerator: share * 10_000, Denominator: typev3.FractionalPercent_MILLION,
				}}
			}
			if len(labels) > 0 {
				rt.GetRoute().MetadataMatch = lbLabels(labels)
				if subsets.Fallback {
					rt.GetRoute().MetadataMatch = lbLabelsOrAny(labels)
				}
			}
		}
		out = append(out, routes...)
	}
	return out
}

// shareUpTo adds the shares of the rules before r to its own. Envoy draws one number per
// request and compares it with the share of each route, so without them r would get only
// what it has more than they do. Earlier rules count if they apply to every request that r
// applies to. If one applies to only some of them, r gets less of those.
func shareUpTo(before []mesh.SubsetRule, r mesh.SubsetRule) uint32 {
	share := r.Percent
	headers, _ := mesh.ParseHeaders(r.Headers)
	for _, b := range before {
		if b.Service != r.Service {
			continue
		}
		wanted, _ := mesh.ParseHeaders(b.Headers)
		applies := true
		for name, value := range wanted {
			applies = applies && headers[name] == value
		}
		if applies {
			share += b.Percent
		}
	}
	return min(100, share)
}

// ruleLabels separates the version, which chooses the cluster, from the other properties.
func ruleLabels(r mesh.SubsetRule) (version string, labels map[string]string) {
	labels, _ = mesh.ParseProperties(r.Properties) // checked when they were set
	version = labels[mesh.PropertyVersion]
	delete(labels, mesh.PropertyVersion)
	return version, labels
}

func ruleHeaders(r mesh.SubsetRule) []*route.HeaderMatcher {
	headers, _ := mesh.ParseHeaders(r.Headers)
	var out []*route.HeaderMatcher
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		out = append(out, &route.HeaderMatcher{
			Name: name,
			HeaderMatchSpecifier: &route.HeaderMatcher_StringMatch{StringMatch: &matcher.StringMatcher{
				MatchPattern: &matcher.StringMatcher_Exact{Exact: headers[name]},
			}},
		})
	}
	return out
}

// subsetSelectors lists the combinations of label names that the rules use, once each.
// They are the same for all services, as a selector without matching endpoints is harmless.
//
// Their own fallback policy is not used for Subsets.Fallback, as it only helps if no
// endpoint has the labels, and not if all that have them are ejected.
func subsetSelectors(s mesh.Subsets) []*subset.Subset_LbSubsetSelector {
	var combinations [][]string
	for _, r := range s.Rules {
		_, labels := ruleLabels(r)
		if names := slices.Sorted(maps.Keys(labels)); len(names) > 0 {
			combinations = append(combinations, names)
		}
	}
	slices.SortFunc(combinations, slices.Compare)
	var out []*subset.Subset_LbSubsetSelector
	for _, names := range slices.CompactFunc(combinations, slices.Equal) {
		out = append(out, &subset.Subset_LbSubsetSelector{Keys: names, FallbackPolicy: subset.Subset_LbSubsetSelector_NO_FALLBACK})
	}
	return out
}

// lbLabelsOrAny makes the load balancer try again without labels if it finds no usable
// endpoint with them.
func lbLabelsOrAny(labels map[string]string) *core.Metadata {
	wanted := lbLabels(labels).FilterMetadata[lbMetadata]
	return &core.Metadata{FilterMetadata: map[string]*structpb.Struct{lbMetadata: {Fields: map[string]*structpb.Value{
		"fallback_list": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{
			structpb.NewStructValue(wanted), structpb.NewStructValue(&structpb.Struct{}),
		}}),
	}}}}
}

func lbLabels(labels map[string]string) *core.Metadata {
	fields := map[string]*structpb.Value{}
	for name, value := range labels {
		fields[name] = structpb.NewStringValue(value)
	}
	return &core.Metadata{FilterMetadata: map[string]*structpb.Struct{lbMetadata: {Fields: fields}}}
}
