package mesh

import (
	"maps"
	"testing"
)

func TestParseProperties(t *testing.T) {
	got, err := ParseProperties("tier=gold,rack=a-1.b")
	if err != nil || !maps.Equal(got, map[string]string{"tier": "gold", "rack": "a-1.b"}) {
		t.Errorf("%v, %v", got, err)
	}
	for _, bad := range []string{"tier", "=gold", "tier=", "tier=gold,", "tier=a,tier=b", "tier=a b", "Tier=a"} {
		if _, err := ParseProperties(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestSubsetRuleValidation(t *testing.T) {
	for rule, ok := range map[SubsetRule]bool{
		{"orders", "dc=east", "", 100}:                        true,
		{"orders", "version=v2", "x-tier=gold,x-user=a", 100}: true,
		{"frontend", "dc=east", "", 100}:                      false, // nothing calls it
		{"orders", "", "", 100}:                               false,
		{"orders", "version=v3", "", 100}:                     false,
		{"orders", "dc=east", "tier=gold", 100}:               false, // would not reach all services
		{"orders", "dc=east", "x-envoy-retry-on=5xx", 100}:    false,
		{"orders", "dc=east", "", 0}:                          false,
		{"orders", "location=here", "", 100}:                  false,
		{"orders", "location=remote", "", 5}:                  true,
	} {
		if err := (Subsets{Rules: []SubsetRule{rule}}).Validate(); (err == nil) != ok {
			t.Errorf("%+v: %v", rule, err)
		}
	}
}

func TestSetProperties(t *testing.T) {
	s := NewStore(func(State) {})
	s.AddInstance(Instance{ID: "orders-east-1", DC: "east"})
	if err := s.SetProperties("orders-east-1", "disk=ssd"); err != nil {
		t.Fatal(err)
	}
	if p := s.State().Instances[0].AllProperties(); p["disk"] != "ssd" || p["dc"] != "east" {
		t.Errorf("%v", p)
	}
	for id, properties := range map[string]string{"orders-east-1": "dc=west", "nope": "disk=ssd"} {
		if s.SetProperties(id, properties) == nil {
			t.Errorf("accepted %s for %s", properties, id)
		}
	}
}
