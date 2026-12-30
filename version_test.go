package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lansteward/internal/gateway"
)

func TestRuntimeVersion(t *testing.T) {
	t.Chdir(t.TempDir())
	const revision = "0123456789abcdef0123456789abcdef01234567"
	original := buildRevision
	t.Cleanup(func() { buildRevision = original })
	buildRevision = revision
	idx, err := compile(seed(), map[string]string{"stream.example.org": "腾讯视频"})
	if err != nil {
		t.Fatal(err)
	}
	s := &service{preview: true, cfg: settings{Config: gateway.Config{Clients: []string{"192.0.2.42"}}}, index: idx}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	get := func(path string, dest any) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://"+console+path, nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: unexpected response %d", path, w.Code)
		}
		if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
			t.Fatal(err)
		}
	}
	var version map[string]any
	get("/api/version", &version)
	if len(version) != 3 || version["gateway_revision"] != revision || version["gateway_status"] != "preview" || version["server_time"] == nil {
		t.Fatalf("unexpected version fields: %v", version)
	}
	var state status
	get("/api/state", &state)
	if state.GatewayRevision != revision || state.Revision != idx.data.Document.Revision || state.Version != idx.version {
		t.Fatal("gateway identity and rule versions must remain independent")
	}
	for _, invalid := range []string{"", "0123456789ab", "2026121201", "unmarked"} {
		buildRevision = invalid
		get("/api/version", &version)
		if version["gateway_revision"] != "" {
			t.Fatal("unexpected build identity")
		}
	}
}

func TestVersionHealth(t *testing.T) {
	for _, tc := range []struct {
		q    quotaView
		want string
		age  int64 // -1 means absent
	}{
		{quotaView{Healthy: true, Meter: "off", LastSample: 10, ServerTime: 11}, "healthy", 1},
		{quotaView{Healthy: true, LastSample: 11, ServerTime: 11}, "healthy", 0},
		{quotaView{Meter: "packet", LastSample: 1, ServerTime: 100}, "unhealthy", 99},
		{quotaView{Meter: "off"}, "unmetered", -1},
		{quotaView{Meter: "off", Policies: []usageView{{Native: &nativeStatus{}}}}, "unhealthy", -1},
		{quotaView{Meter: "off", Error: "failed"}, "unhealthy", -1},
		{quotaView{Healthy: true, Standby: true}, "standby", -1},
		{quotaView{Mode: "preview", Healthy: true, LastSample: 2, ServerTime: 5}, "preview", -1},
		{quotaView{LastSample: 12, ServerTime: 11}, "unhealthy", -1},
	} {
		got := versionFor(tc.q)
		if got.GatewayStatus != tc.want || (got.SampleAge == nil) != (tc.age < 0) ||
			got.SampleAge != nil && *got.SampleAge != tc.age {
			t.Errorf("expected status %s, age %d, got %+v", tc.want, tc.age, got)
		}
	}
}
