package xds

import (
	"slices"
	"testing"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/types/known/anypb"

	"tryxds/internal/mesh"
)

func TestOnlyChangedConfigurationGetsNewVersion(t *testing.T) {
	s := NewServer()
	versions := func(id string) string {
		snap := s.current[id]
		return "CDS" + snap.GetVersion(resource.ClusterType) + " EDS" + snap.GetVersion(resource.EndpointType) +
			" LDS" + snap.GetVersion(resource.ListenerType) + " RDS" + snap.GetVersion(resource.RouteType)
	}
	check := func(step, east, west string) {
		t.Helper()
		if e, w := versions("orders-east-1"), versions("orders-west-1"); e != east || w != west {
			t.Errorf("%s: east %s, west %s", step, e, w)
		}
	}

	st := testState()
	s.Publish(st)
	s.Publish(st)
	check("republish", "CDS1 EDS1 LDS1 RDS1", "CDS1 EDS1 LDS1 RDS1")

	st.Overrides = map[string]mesh.Faults{"orders-west-1": {AbortStatus: 500, AbortPercent: 5}}
	s.Publish(st)
	check("fault at west", "CDS1 EDS1 LDS1 RDS1", "CDS1 EDS1 LDS1 RDS2")

	st.Instances = append(slices.Clone(st.Instances), mesh.Instance{ID: "orders-west-2", Service: "orders", Version: "v1", DC: "west", IP: "10.0.0.3", Status: mesh.Ready})
	s.Publish(st)
	check("new instance, which can also be chosen by header", "CDS1 EDS2 LDS1 RDS2", "CDS1 EDS2 LDS1 RDS3")

	st.Settings.LoadBalancing.Algorithm = mesh.LeastRequestFullScan
	s.Publish(st)
	check("load balancing, which also needs endpoints", "CDS2 EDS3 LDS1 RDS2", "CDS2 EDS3 LDS1 RDS3")

	st.Settings.LoadBalancing.LocalPercent = 60
	s.Publish(st)
	st.Settings.LoadBalancing.LocalPercent = 70
	s.Publish(st)
	check("another local share needs no new clusters", "CDS3 EDS5 LDS1 RDS2", "CDS3 EDS5 LDS1 RDS3")

	st.Settings.Canary = mesh.Canary{Service: "orders", Percent: 5}
	s.Publish(st)
	check("canary needs only routes", "CDS3 EDS5 LDS1 RDS3", "CDS3 EDS5 LDS1 RDS4")

	st.Instances = st.Instances[:1]
	s.Publish(st)
	if len(s.current) != 1 {
		t.Errorf("configuration of removed instances is kept: %d", len(s.current))
	}
}

func routeResponse(nonce, version string, deadlineMs uint32) *discovery.DiscoveryResponse {
	return &discovery.DiscoveryResponse{
		TypeUrl: resource.RouteType, Nonce: nonce, VersionInfo: version,
		Resources: []*anypb.Any{
			mustAny(inboundRoutes(0, mesh.Faults{})),
			mustAny(outboundRoutes(mesh.Settings{DeadlineMs: deadlineMs}, nil)),
		},
	}
}

func TestHistoryTracksAnswers(t *testing.T) {
	h := newHistory()
	start := time.Now()
	answer := func(nonce string, problem *status.Status) *Update {
		return h.received(7, &discovery.DiscoveryRequest{
			Node: &core.Node{Id: "a"}, TypeUrl: resource.RouteType, ResponseNonce: nonce, ErrorDetail: problem,
		}, start.Add(5*time.Millisecond))
	}

	h.sent(7, "a", routeResponse("1", "1", 0), start)
	answer("1", nil)
	h.sent(7, "a", routeResponse("2", "2", 100), start)
	if got := h.Sidecars()["a"].Types["RDS"]; got.Latest.Status != Waiting || got.AcceptedVersion != "1" {
		t.Errorf("before the answer: %+v", got)
	}
	if u := answer("2", &status.Status{Message: "bad route"}); u == nil || u.Error != "bad route" {
		t.Errorf("rejection not returned: %+v", u)
	}
	answer("2", nil) // a subscription change, not a second answer

	s := h.Sidecars()["a"]
	if got := s.Types["RDS"]; !s.Connected || got.Latest.Status != Rejected || got.AcceptedVersion != "1" {
		t.Errorf("after rejection: %+v", s)
	}
	u := h.Updates()[0]
	if u.AnswerMs != 5 || !slices.Equal(u.Changed, []string{"outbound"}) {
		t.Errorf("latest update: %+v", u)
	}
	res, _ := h.Resources(u.ID)
	if len(res) != 2 || res[0].Before != res[0].After || res[1].Before == res[1].After {
		t.Errorf("resources: %+v", res)
	}

	// The rejected update was never applied, so going back to the first changes nothing.
	h.sent(7, "a", routeResponse("3", "3", 0), start)
	if got := h.Updates()[0].Changed; len(got) != 0 {
		t.Errorf("changed after rejection: %v", got)
	}

	h.closed(7)
	if h.Sidecars()["a"].Connected {
		t.Error("still connected after the stream closed")
	}
}

func TestHistoryIsBounded(t *testing.T) {
	h := newHistory()
	for range historySize + 3 {
		h.sent(1, "a", routeResponse("n", "1", 0), time.Now())
	}
	got := h.Updates()
	if len(got) != historySize || got[0].ID != historySize+3 {
		t.Errorf("%d updates, newest %d", len(got), got[0].ID)
	}
	if _, ok := h.Resources(1); ok {
		t.Error("oldest update still kept")
	}
}
