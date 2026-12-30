package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestAuthenticatedVersion(t *testing.T) {
	const gateway = "0123456789abcdef0123456789abcdef01234567"
	const console = "abcdef0123456789abcdef0123456789abcdef01"
	original := buildRevision
	t.Cleanup(func() { buildRevision = original })
	buildRevision = console
	cfg := testConfig(t)
	ui := openTestUI(t, cfg)
	ui.request(t, "GET", "/api/version", "", nil, nil, 401)
	if _, b := ui.request(t, "GET", "/healthz", "", nil, nil, 200); string(b) != "ok\n" {
		t.Fatal("public health must stay independent of gateway identity and availability")
	}
	login, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	session := login.Cookies()[0]
	ui.request(t, "GET", "/api/version", "", session, http.Header{"Sec-Fetch-Site": {"cross-site"}}, 403)
	read := func() runtimeVersion {
		t.Helper()
		res, b := ui.request(t, "GET", "/api/version?client=private", "", session, http.Header{"Authorization": {"private"}}, 200)
		var got runtimeVersion
		if res.Header.Get("Cache-Control") != "no-store" || strings.Contains(string(b), "private") || json.Unmarshal(b, &got) != nil {
			t.Fatal("invalid or unsafe version response")
		}
		return got
	}
	if got := read(); got.GatewayStatus != "unavailable" || got.ConsoleRevision != console || got.GatewayRevision != "" {
		t.Fatalf("missing gateway: %+v", got)
	}
	ln, err := net.Listen("unix", cfg.socket)
	if err != nil {
		t.Fatal(err)
	}
	type reply struct {
		code int
		body string
	}
	replies := make(chan reply, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/version" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected internal request")
		}
		response := <-replies
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(response.code)
		io.WriteString(w, response.body)
	})}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close() })
	replies <- reply{200, `{"gateway_status":"healthy","gateway_revision":"` + gateway + `","console_revision":"private","server_time":1800000000,"sample_age_seconds":0,"clients":["private"]}`}
	if got := read(); got.ConsoleRevision != console || got.GatewayRevision != gateway || got.GatewayStatus != "healthy" || got.ServerTime != 1800000000 || got.SampleAge == nil || *got.SampleAge != 0 {
		t.Fatalf("independent builds: %+v", got)
	}
	for _, tc := range []struct {
		reply
		want string
	}{
		{reply{404, "private"}, "unsupported"},
		{reply{405, "private"}, "unsupported"},
		{reply{503, "private"}, "unavailable"},
		{reply{200, `{"gateway_status":"healthy","gateway_revision":"private"}`}, "unavailable"},
		{reply{200, `{"gateway_status":"healthy","sample_age_seconds":-1}`}, "unavailable"},
		{reply{200, `{"gateway_status":"private"}`}, "unavailable"},
		{reply{200, `{"gateway_status":"healthy"}` + strings.Repeat(" ", 1024)}, "unavailable"},
		{reply{200, `{"gateway_status":"unhealthy"}`}, "unhealthy"},
	} {
		replies <- tc.reply
		if got := read(); got.GatewayStatus != tc.want || got.ConsoleRevision != console || got.GatewayRevision != "" || got.SampleAge != nil {
			t.Fatalf("want %s, got %+v", tc.want, got)
		}
	}
	buildRevision = "local"
	replies <- reply{200, `{"gateway_status":"preview","console_revision":"` + gateway + `"}`}
	if got := read(); got.ConsoleRevision != "" || got.GatewayStatus != "preview" {
		t.Fatal("a gateway cannot supply the console build")
	}
}
