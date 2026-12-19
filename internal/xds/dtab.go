package xds

import (
	"fmt"
	"regexp"
	"strings"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	route "github.com/envoyproxy/go-control-plane/envoy/config/route/v3"
	lua "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/lua/v3"
	matcher "github.com/envoyproxy/go-control-plane/envoy/type/matcher/v3"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	"tryxds/internal/mesh"
)

// A request can choose the instance for a service with a header like
//
//	dtab-local: /s/orders => /i/orders-east-1; /s/inventory => /i/inventory-west-1
//
// Routes match the rule and name the instance's address. The Lua filter then makes it
// the only host that the router may use. Without that host the request fails.
const (
	dtabFilter = "envoy.filters.http.lua"
	dtabScript = `
function envoy_on_request(handle)
  local host = handle:filterContext():get("host")
  if host ~= nil then
    handle:setUpstreamOverrideHost(host, true)
  end
end
`
)

// dtabErrors are the routes that answer requests with an unusable header.
func dtabErrors() []*route.Route {
	// The first service is left out: nothing in the mesh calls it.
	names := mesh.Services[1:]
	rule := `\s*/s/(` + strings.Join(names, "|") + `)\s*=>\s*/i/[\w-]+\s*`
	valid := dtabMatch(`\s*|` + rule + `(;` + rule + `)*;?\s*`)
	valid.Headers[0].InvertMatch = true // a missing header does not match either way
	var twice []string
	for _, n := range names {
		twice = append(twice, `.*/s/`+n+`\s*=>.*/s/`+n+`\s*=>.*`)
	}
	return []*route.Route{
		respond(valid, 400, fmt.Sprintf(`%s must look like "/s/orders => /i/orders-east-1", with ";" between rules, for these services: %s`,
			mesh.DtabHeader, strings.Join(names, ", "))),
		respond(dtabMatch(strings.Join(twice, "|")), 400, mesh.DtabHeader+" has two rules for one service"),
	}
}

// dtabRoutes send requests to the instance of a service that the header chooses, and
// fail them if there is no such instance. They come before the canary's routes, so the
// instance can be of any version.
func dtabRoutes(service string, instances []mesh.Instance, deadlineMs uint32) []*route.Route {
	const before, after = `(.*;)?\s*`, `\s*(;.*)?`
	var routes []*route.Route
	for _, i := range instances {
		if i.Service != service || i.Status != mesh.Ready {
			continue
		}
		host, err := structpb.NewStruct(map[string]any{"host": fmt.Sprintf("%s:%d", i.IP, mesh.InboundPort)})
		if err != nil {
			panic(err) // only for invalid UTF-8
		}
		routes = append(routes, &route.Route{
			Match: dtabMatch(before + `/s/` + service + `\s*=>\s*/i/` + regexp.QuoteMeta(i.ID) + after),
			Action: &route.Route_Route{Route: &route.RouteAction{
				ClusterSpecifier: &route.RouteAction_Cluster{Cluster: clusterName(service, i.Version)},
				Timeout:          millis(deadlineMs),
				// No retries: Envoy would send them to any instance.
			}},
			TypedPerFilterConfig: map[string]*anypb.Any{dtabFilter: mustAny(&lua.LuaPerRoute{FilterContext: host})},
		})
	}
	return append(routes, respond(dtabMatch(before+`/s/`+service+`\s*=>.*`), 503,
		fmt.Sprintf("the %s instance chosen by %s is not available", service, mesh.DtabHeader)))
}

func dtabLua() *lua.Lua {
	return &lua.Lua{DefaultSourceCode: inlineString(dtabScript)}
}

// dtabMatch matches requests whose whole header value matches the regex.
func dtabMatch(regex string) *route.RouteMatch {
	return matchHeader(mesh.DtabHeader, regex)
}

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
		Match:  match,
		Action: &route.Route_DirectResponse{DirectResponse: &route.DirectResponseAction{Status: status, Body: inlineString(body)}},
	}
}

func inlineString(s string) *core.DataSource {
	return &core.DataSource{Specifier: &core.DataSource_InlineString{InlineString: s}}
}
