// Package xds translates mesh state into Envoy configuration and serves it over ADS.
package xds

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strconv"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/envoyproxy/go-control-plane/pkg/server/v3"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"tryxds/internal/mesh"
)

// Port is where sidecars connect to the control plane.
const Port = 18000

// Server keeps one configuration snapshot per sidecar.
type Server struct {
	History *History
	cache   cache.SnapshotCache
	current map[string]*cache.Snapshot // by instance ID
}

func NewServer() *Server {
	return &Server{
		History: newHistory(),
		cache:   cache.NewSnapshotCache(true, cache.IDHash{}, nil),
		current: map[string]*cache.Snapshot{},
	}
}

// Publish sends each sidecar the configuration types that differ from what it has.
// Calls must not overlap; mesh.Store guarantees that for its change callback.
func (s *Server) Publish(st mesh.State) {
	for _, i := range st.Instances {
		snap, err := buildSnapshot(st, i)
		if err == nil {
			setVersions(snap, s.current[i.ID])
			s.current[i.ID] = snap
			err = s.cache.SetSnapshot(context.Background(), i.ID, snap)
		}
		if err != nil {
			slog.Error("publish config", "instance", i.ID, "err", err)
		}
	}
	for id := range s.current {
		if !slices.ContainsFunc(st.Instances, func(i mesh.Instance) bool { return i.ID == id }) {
			delete(s.current, id)
			s.cache.ClearSnapshot(id)
		}
	}
}

// setVersions numbers each configuration type, counting up from the previous
// snapshot only if the content changed. The cache sends only new versions.
//
// Endpoints also get a new version when clusters change: Envoy rebuilds a changed
// cluster and waits for its endpoints, for 15s if they are not sent again.
func setVersions(snap, previous *cache.Snapshot) {
	changed := func(t types.ResponseType) bool {
		return !sameResources(previous.Resources[t].Items, snap.Resources[t].Items)
	}
	for t := range snap.Resources {
		version := 1
		if previous != nil {
			version, _ = strconv.Atoi(previous.Resources[t].Version)
			if changed(types.ResponseType(t)) || t == int(types.Endpoint) && changed(types.Cluster) {
				version++
			}
		}
		snap.Resources[t].Version = strconv.Itoa(version)
	}
}

func sameResources(a, b map[string]types.ResourceWithTTL) bool {
	return maps.EqualFunc(a, b, func(x, y types.ResourceWithTTL) bool {
		return proto.Equal(x.Resource, y.Resource)
	})
}

// Serve blocks until ctx is done.
func (s *Server) Serve(ctx context.Context) error {
	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", Port))
	if err != nil {
		return err
	}
	callbacks := server.CallbackFuncs{
		StreamRequestFunc: func(_ context.Context, stream int64, r *discovery.DiscoveryRequest) error {
			if u := s.History.received(stream, r, time.Now()); u != nil {
				// A rejection carries the version still in use. The cache would take
				// that as a request for the rejected version and resend it forever.
				r.VersionInfo = u.Version
				slog.Error("sidecar rejected config", "instance", u.Sidecar, "type", u.Type, "version", u.Version, "err", u.Error)
			}
			return nil
		},
		StreamResponseFunc: func(_ context.Context, stream int64, req *discovery.DiscoveryRequest, res *discovery.DiscoveryResponse) {
			s.History.sent(stream, req.GetNode().GetId(), res, time.Now())
		},
		StreamClosedFunc: func(_ context.Context, stream int64, _ *core.Node) {
			s.History.closed(stream)
		},
	}
	g := grpc.NewServer()
	discovery.RegisterAggregatedDiscoveryServiceServer(g, server.NewServer(ctx, s.cache, callbacks))
	context.AfterFunc(ctx, g.Stop)
	return g.Serve(lis)
}

// Bootstrap returns the static Envoy configuration of an instance's sidecar.
// Everything else arrives over ADS from controlPlaneHost.
func Bootstrap(i mesh.Instance, controlPlaneHost string) string {
	return fmt.Sprintf(`
node:
  id: %s
  cluster: %s
  locality: { region: %s }
layered_runtime:
  layers:
  - name: static
    static_layer:
      # Envoy rejects larger regexes. The default of 100 is too small for our routes.
      re2.max_program_size.error_level: 2000
admin:
  address: { socket_address: { address: 0.0.0.0, port_value: %d } }
dynamic_resources:
  ads_config:
    api_type: GRPC
    transport_api_version: V3
    grpc_services: [{ envoy_grpc: { cluster_name: xds } }]
  lds_config: { resource_api_version: V3, ads: {} }
  cds_config: { resource_api_version: V3, ads: {} }
static_resources:
  clusters:
  - name: xds
    type: STRICT_DNS
    connect_timeout: 1s
    typed_extension_protocol_options:
      envoy.extensions.upstreams.http.v3.HttpProtocolOptions:
        "@type": type.googleapis.com/envoy.extensions.upstreams.http.v3.HttpProtocolOptions
        explicit_http_config: { http2_protocol_options: {} }
    load_assignment:
      cluster_name: xds
      endpoints:
      - lb_endpoints:
        - endpoint: { address: { socket_address: { address: %s, port_value: %d } } }
`, i.ID, i.Service, i.DC, mesh.AdminPort, controlPlaneHost, Port)
}
