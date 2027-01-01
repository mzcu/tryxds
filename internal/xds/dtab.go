package xds

import (
	"fmt"
	"strings"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	toMetadata "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/header_to_metadata/v3"
	matcher "github.com/envoyproxy/go-control-plane/envoy/type/matcher/v3"
	"google.golang.org/protobuf/types/known/anypb"

	"tryxds/internal/mesh"
)

// A request can choose the instance for a service with a header like
//
//	dtab-local: /s/orders => /i/orders-east-1; /s/inventory => /i/inventory-west-1
//
// Endpoints are labelled with their instance's ID. The route for such requests makes a
// filter copy the ID from the header to the request's metadata, and the load balancer
// then considers only endpoints with that label. Without one the request fails.
const (
	toMetadataFilter = "envoy.filters.http.header_to_metadata"
	lbMetadata       = "envoy.lb" // where load balancers look for labels
	// Not mesh.PropertyInstance, as calls fail without a match here, whatever subset rules say.
	instanceLabel = "dtab-instance"
)

// dtabErrors are the routes that answer requests with an unusable header.
func dtabErrors() []*route.Route {
	// The first service is left out: nothing in the mesh calls it.
	names := mesh.Services[1:]
	rule := `\s*/s/(` + strings.Join(names, "|") + `)\s*=>\s*/i/[\w-]+\s*`
	valid := matchHeader(mesh.DtabHeader, `\s*|`+rule+`(;`+rule+`)*;?\s*`)
	valid.Headers[0].InvertMatch = true // a missing header does not match either way
	var twice []string
	for _, n := range names {
		twice = append(twice, `.*/s/`+n+`\s*=>.*/s/`+n+`\s*=>.*`)
	}
	return []*route.Route{
		respond(valid, 400, fmt.Sprintf(`%s must look like "/s/orders => /i/orders-east-1", with ";" between rules, for these services: %s`,
			mesh.DtabHeader, strings.Join(names, ", "))),
		respond(matchHeader(mesh.DtabHeader, strings.Join(twice, "|")), 400, mesh.DtabHeader+" has two rules for one service"),
	}
}

// dtabRoute is for requests that choose an instance of the service by an ID that starts
// with idPrefix. It has to come before routes for other requests.
func dtabRoute(service, idPrefix string, action *route.RouteAction) *route.Route {
	rule := `(.*;)?\s*/s/` + service + `\s*=>\s*/i/`
	return &route.Route{
		Match:  matchHeader(mesh.DtabHeader, rule+idPrefix+`.*`),
		Action: &route.Route_Route{Route: action},
		TypedPerFilterConfig: map[string]*anypb.Any{toMetadataFilter: mustAny(&toMetadata.Config{
			RequestRules: []*toMetadata.Config_Rule{{
				Header: mesh.DtabHeader,
				OnHeaderPresent: &toMetadata.Config_KeyValuePair{
					MetadataNamespace: lbMetadata,
					Key:               instanceLabel,
					RegexValueRewrite: &matcher.RegexMatchAndSubstitute{
						Pattern:      &matcher.RegexMatcher{Regex: rule + `([\w-]+).*`},
						Substitution: `\2`,
					},
				},
			}},
		})},
	}
}

// matchHeader matches requests whose whole header value matches the regex.
func matchHeader(name, regex string) *route.RouteMatch {
	m := matchAll()
	m.Headers = []*route.HeaderMatcher{{
		Name: name,
		HeaderMatchSpecifier: &route.HeaderMatcher_StringMatch{StringMatch: &matcher.StringMatcher{
			MatchPattern: &matcher.StringMatcher_SafeRegex{SafeRegex: &matcher.RegexMatcher{Regex: regex}},
		}},
	}}
	return m
}

func respond(match *route.RouteMatch, status uint32, body string) *route.Route {
	return &route.Route{
		Match: match,
		Action: &route.Route_DirectResponse{DirectResponse: &route.DirectResponseAction{
			Status: status,
			Body:   &core.DataSource{Specifier: &core.DataSource_InlineString{InlineString: body}},
		}},
	}
}
