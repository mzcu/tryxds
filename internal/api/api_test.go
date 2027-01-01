package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"tryxds/internal/incident"
	"tryxds/internal/mesh"
	"tryxds/internal/telemetry"
	"tryxds/internal/xds"
)

func TestFaultOverrideLifecycle(t *testing.T) {
	published := 0
	store := mesh.NewStore(func(mesh.State) { published++ })
	store.AddInstance(mesh.Instance{ID: "orders-east-1", Service: "orders", DC: "east"})
	h := New(nil, store, incident.NewRunner(t.Context(), store), telemetry.NewCollector(func() []mesh.Instance { return nil }), xds.NewServer().History, t.TempDir())

	call := func(method, path, body string) (int, meshView) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		var v meshView
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, v
	}

	const faults = "/api/instances/orders-east-1/faults"
	_, v := call("PUT", faults, `{"delayMs":100,"delayPercent":50,"abortStatus":500,"abortPercent":0}`)
	if i := v.Instances[0]; !i.Overridden || i.Faults.DelayMs != 100 {
		t.Errorf("after PUT: %+v", i)
	}
	_, v = call("DELETE", faults, "")
	if i := v.Instances[0]; i.Overridden || i.Faults != v.Settings.Faults {
		t.Errorf("after DELETE: %+v", i)
	}
	if published != 3 {
		t.Errorf("published %d times, want 3", published)
	}

	call("PUT", faults, `{"delayMs":100,"delayPercent":50,"abortStatus":500,"abortPercent":0}`)
	_, v = call("DELETE", "/api/settings", "")
	if v.Instances[0].Overridden || !reflect.DeepEqual(v.Settings, mesh.DefaultSettings()) {
		t.Errorf("after reset: %+v", v)
	}

	for path, body := range map[string]string{
		"/api/instances/nope/faults": `{"abortStatus":500}`,
		faults:                       `{"abortStatus":200}`,
		"/api/settings":              `{"loadBalancing":{"algorithm":"fastest"}}`,
	} {
		if code, _ := call("PUT", path, body); code != http.StatusBadRequest {
			t.Errorf("PUT %s %s = %d, want 400", path, body, code)
		}
	}
}
