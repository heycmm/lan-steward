package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const testOrigin = "https://console.example.org:8443"
const signIn = `{"username":"operator","password":"test-only","remember":true}`

type testUI struct {
	*httptest.Server
	app *consoleServer
}

func openTestUI(t *testing.T, cfg consoleConfig) testUI {
	t.Helper()
	app, err := newConsole(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	t.Cleanup(app.transport.CloseIdleConnections)
	return testUI{server, app}
}

func testConfig(t *testing.T) consoleConfig {
	t.Helper()
	t.Chdir(t.TempDir())
	hash, err := bcrypt.GenerateFromPassword([]byte("test-only"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("site/assets", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("downloads", 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"site/index.html": "page", "site/assets/app.js": "js", "downloads/lan-steward.apk": "android"} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return consoleConfig{origin: testOrigin, user: "operator", cidr: "127.0.0.1/32", site: "site", downloads: "downloads", sessions: "sessions", socket: "gateway.sock", hash: hash}
}

func (ui testUI) request(t *testing.T, method, p, body string, cookie *http.Cookie, extra http.Header, want int) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, ui.URL+p, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = ui.app.host
	if method == "POST" {
		req.Header.Set("Origin", testOrigin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LAN-Steward", "1")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range extra {
		req.Header[k] = v
	}
	res, err := ui.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		t.Fatalf("%s %s: got %d, want %d, read error %v", method, p, res.StatusCode, want, err)
	}
	return res, b
}

func TestConsoleSessionsAndDownload(t *testing.T) {
	cfg := testConfig(t)
	ui := openTestUI(t, cfg)
	for _, site := range []string{"same-origin", "none", "cross-site"} {
		res, page := ui.request(t, "GET", "/index.html", "", nil, http.Header{"Sec-Fetch-Site": {site}}, 200)
		if res.Header.Get("Cache-Control") != "no-store" || string(page) != "page" {
			t.Fatal("incorrect login page")
		}
	}
	ui.request(t, "GET", "/assets/app.js", "", nil, nil, 200)
	ui.request(t, "GET", "/healthz", "", nil, nil, 200)
	if err := os.Symlink("../../sessions/sessions.json", "site/assets/escape"); err != nil {
		t.Fatal(err)
	}
	ui.request(t, "GET", "/assets/escape", "", nil, nil, 404)
	for _, route := range []string{"/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk", "/api/state", "/admin/devices", "/admin/logs", "/admin/catalog"} {
		ui.request(t, "GET", route, "", nil, nil, 401)
	}
	_, b := ui.request(t, "GET", "/auth/session", "", nil, nil, 200)
	var state sessionView
	if err := json.Unmarshal(b, &state); err != nil || state.Authenticated || state.Username != "" || state.Expires != 0 || !state.Download {
		t.Fatal("unexpected anonymous session")
	}
	res, b := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	if err := json.Unmarshal(b, &state); err != nil || !state.Authenticated || state.Username != "operator" || len(res.Cookies()) != 1 {
		t.Fatal("failed to establish session")
	}
	persistent := res.Cookies()[0]
	if !persistent.Secure || !persistent.HttpOnly || persistent.SameSite != http.SameSiteStrictMode || persistent.Path != "/" || persistent.MaxAge != 2592000 || persistent.Expires.Unix() != state.Expires {
		t.Fatal("invalid persistent cookie")
	}
	res, _ = ui.request(t, "POST", "/auth/login", strings.Replace(signIn, "true", "false", 1), nil, nil, 200)
	temporary := res.Cookies()[0]
	if !temporary.Expires.IsZero() || temporary.MaxAge != 0 {
		t.Fatal("browser session was persisted on the client")
	}
	saved, err := os.ReadFile("sessions/sessions.json")
	if err != nil || bytes.Contains(saved, []byte(temporary.Value)) || bytes.Contains(saved, []byte(persistent.Value)) || bytes.Contains(saved, []byte("operator")) {
		t.Fatal("unsafe session storage")
	}
	ui.request(t, "POST", "/auth/logout", "{}", temporary, nil, 200)
	ui.Close()
	ui = openTestUI(t, cfg)
	ui.request(t, "GET", "/api/state", "", temporary, nil, 401)
	_, b = ui.request(t, "GET", "/auth/session", "", persistent, nil, 200)
	if err := json.Unmarshal(b, &state); err != nil || !state.Authenticated {
		t.Fatal("remembered session not restored")
	}
	for _, route := range []string{"/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk"} {
		_, b = ui.request(t, "GET", route, "", persistent, nil, 200)
		if string(b) != "android" {
			t.Fatal("wrong package")
		}
	}
	if err := ui.app.store.prune(time.Now().Add(31 * 24 * time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	ui.request(t, "GET", "/downloads/lan-steward.apk", "", persistent, nil, 401)
}

func TestConsoleBoundaries(t *testing.T) {
	cfg := testConfig(t)
	for _, port := range []string{"1023", "65536", "08788", "+8788", "8788 ", "8788/other"} {
		bad := cfg
		bad.relayPort = port
		if _, err := newConsole(bad); err == nil {
			t.Fatalf("accepted invalid relay port %q", port)
		}
	}
	ui := openTestUI(t, cfg)
	for _, headers := range []http.Header{
		{"Origin": nil}, {"Origin": {"null"}}, {"Origin": {"https://other.example"}}, {"Origin": {testOrigin, testOrigin}},
		{"Sec-Fetch-Site": {"cross-site"}}, {"X-Lan-Steward": nil}, {"Content-Type": {"text/plain"}},
	} {
		ui.request(t, "POST", "/auth/login", signIn, nil, headers, 403)
	}
	ui.request(t, "POST", "/auth/login", strings.Repeat("x", 65537), nil, nil, 413)
	for i := 0; i < 6; i++ {
		ui.request(t, "POST", "/auth/login", strings.Replace(signIn, "test-only", "incorrect", 1), nil, nil, 401)
	}
	ui.request(t, "POST", "/auth/login", signIn, nil, http.Header{"X-Forwarded-For": {"192.0.2.9"}}, 429)
	cfg.cidr = "192.0.2.0/24"
	openTestUI(t, cfg).request(t, "GET", "/", "", nil, http.Header{"X-Forwarded-For": {"192.0.2.1"}}, 403)
}

func TestConsoleUnixProxy(t *testing.T) {
	for _, tc := range []struct{ name, port, host string }{
		{"default", "", "127.0.0.1:8788"},
		{"custom", "8790", "127.0.0.1:8790"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testConsoleUnixProxy(t, tc.port, tc.host)
		})
	}
}

func testConsoleUnixProxy(t *testing.T, port, upstreamHost string) {
	t.Helper()
	cfg := testConfig(t)
	cfg.relayPort = port
	ln, err := net.Listen("unix", cfg.socket)
	if err != nil {
		t.Fatal(err)
	}
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != upstreamHost || r.Header.Get("Origin") != "http://"+upstreamHost || r.Header.Get("X-LAN-Steward") != "1" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("wrong upstream origin or media type")
		}
		if r.URL.RawQuery != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Private") != "" || r.Header.Get("X-Forwarded-For") != "" {
			t.Error("client metadata leaked")
		}
		w.Header().Set("Set-Cookie", "untrusted=1")
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.Copy(w, r.Body); err != nil {
			t.Error(err)
		}
	})}
	go func() {
		if err := backend.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		if err := backend.Close(); err != nil {
			t.Error(err)
		}
	})
	ui := openTestUI(t, cfg)
	res, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	headers := http.Header{"Authorization": {"test-only"}, "X-Private": {"test-only"}, "X-Forwarded-For": {"192.0.2.1"}}
	res, body := ui.request(t, "POST", "/api/policy?ignore=1", `{"action":"pause"}`, res.Cookies()[0], headers, 200)
	if len(res.Cookies()) != 0 || string(body) != `{"action":"pause"}` {
		t.Fatal("proxy did not isolate upstream headers and preserve the request body")
	}
}

func TestBoundedSessionsAndCredentialRotation(t *testing.T) {
	cfg := testConfig(t)
	s, err := openSessions(cfg.sessions, cfg.user, cfg.hash)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var first, last string
	for i := 0; i <= maxSessions; i++ {
		cookie, _, err := s.issue("", true, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = cookie.Value
		}
		last = cookie.Value
	}
	if len(s.expires) != maxSessions || s.expiry(first, now.Unix()) != 0 || s.expiry(last, now.Unix()) == 0 {
		t.Fatal("session limit was not enforced")
	}
	rotated, err := bcrypt.GenerateFromPassword([]byte("rotated-test-only"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := openSessions(cfg.sessions, cfg.user, rotated)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.expiry(last, now.Unix()) != 0 {
		t.Fatal("credential rotation retained a session")
	}
}
