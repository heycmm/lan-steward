package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPConsoleRememberAndLogout(t *testing.T) {
	cfg := testConfig(t)
	cfg.origin, cfg.cidr = "http://127.0.0.1:18085", "127.0.0.1/32"
	open := func() testUI {
		t.Helper()
		app, err := newConsole(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ui := testUI{httptest.NewServer(app), app}
		t.Cleanup(ui.Close)
		t.Cleanup(app.transport.CloseIdleConnections)
		return ui
	}
	ui := open()
	session := func(cookie *http.Cookie) sessionView {
		t.Helper()
		_, body := ui.request(t, "GET", "/auth/session", "", cookie, nil, 200)
		var view sessionView
		if err := json.Unmarshal(body, &view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	if session(nil).Authenticated {
		t.Fatal("anonymous HTTP request was authenticated")
	}
	ui.request(t, "GET", "/api/state", "", nil, nil, 401)
	ui.request(t, "POST", "/auth/login", signIn, nil, http.Header{"Origin": {"http://127.0.0.1:18086"}}, 403)
	ui.request(t, "POST", "/auth/login", signIn, nil, http.Header{"Origin": nil}, 403)
	origin := http.Header{"Origin": {cfg.origin}}
	start := time.Now()
	res, _ := ui.request(t, "POST", "/auth/login", signIn, nil, origin, 200)
	cookies := res.Cookies()
	if len(cookies) != 1 {
		t.Fatal("expected one HTTP session cookie")
	}
	cookie := cookies[0]
	if strings.HasPrefix(cookie.Name, "__Host-") || strings.HasPrefix(cookie.Name, "__Secure-") ||
		cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode ||
		cookie.MaxAge != 30*86400 || cookie.Expires.Unix() < start.Unix()+30*86400 ||
		cookie.Expires.Unix() > time.Now().Unix()+30*86400 {
		t.Fatal("invalid remembered HTTP cookie attributes")
	}
	ui.Close()
	ui = open()
	if view := session(cookie); !view.Authenticated || view.Username != cfg.user || view.Expires != cookie.Expires.Unix() {
		t.Fatal("HTTP session did not survive service restart")
	}
	ui.request(t, "POST", "/auth/logout", "{}", cookie, http.Header{"Origin": {"https://127.0.0.1:18085"}}, 403)
	res, _ = ui.request(t, "POST", "/auth/logout", "{}", cookie, origin, 200)
	if deleted := res.Cookies(); len(deleted) != 1 || deleted[0].Name != cookie.Name || deleted[0].MaxAge >= 0 || deleted[0].Secure {
		t.Fatal("HTTP logout did not remove the cookie")
	}
	ui.Close()
	ui = open()
	if session(cookie).Authenticated {
		t.Fatal("revoked HTTP cookie was accepted after restart")
	}
	ui.request(t, "GET", "/api/state", "", cookie, nil, 401)
}

func TestHTTPConsoleNetworks(t *testing.T) {
	cfg := testConfig(t)
	for _, tc := range []struct{ host, cidr, remote string }{
		{"10.0.1.2", "10.0.1.0/24", "10.0.1.42:1234"},
		{"172.16.1.2", "172.16.1.0/24", "172.16.1.42:1234"},
		{"192.168.1.2", "192.168.1.0/24", "192.168.1.42:1234"},
	} {
		cfg.origin, cfg.cidr = "http://"+tc.host+":18085", tc.cidr
		app, err := newConsole(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.transport.CloseIdleConnections)
		// Only substitute the peer address; the HTTP connection stays on loopback.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.RemoteAddr = tc.remote
			app.ServeHTTP(w, r)
		}))
		t.Cleanup(server.Close)
		testUI{server, app}.request(t, "GET", "/auth/session", "", nil, nil, 200)
		other := httptest.NewServer(app)
		t.Cleanup(other.Close)
		testUI{other, app}.request(t, "GET", "/auth/session", "", nil, http.Header{"X-Forwarded-For": {tc.host}}, 403)
	}
	cfg.origin = "http://127.0.0.1:18085"
	for _, cidr := range []string{"0.0.0.0/0", "203.0.113.0/24", "192.168.0.0/15", "172.16.0.0/11"} {
		cfg.cidr = cidr
		if _, err := newConsole(cfg); err == nil {
			t.Fatalf("accepted management CIDR %s outside private ranges", cidr)
		}
	}
}

func TestPrivateVPNPhone(t *testing.T) {
	cfg := testConfig(t)
	cfg.origin, cfg.cidr = "http://192.168.10.20:18085", "192.168.10.0/24"
	phone := "192.168.79.3"
	open := func(peer string) testUI {
		app, err := newConsole(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ui := testUI{httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.RemoteAddr = peer + ":30000"
			app.ServeHTTP(w, r)
		})), app}
		t.Cleanup(ui.Close)
		t.Cleanup(app.transport.CloseIdleConnections)
		return ui
	}
	// A phone on its private tunnel previously received 403 on the first GET.
	open(phone).request(t, "GET", "/", "", nil, nil, 403)
	cfg.vpnIP = phone
	ui := open(phone)
	headers := http.Header{"Origin": {cfg.origin}}
	ui.request(t, "GET", "/", "", nil, nil, 200)
	ui.request(t, "GET", "/api/quotas", "", nil, nil, 401)
	ui.request(t, "POST", "/auth/login", signIn, nil, http.Header{"Origin": {"null"}}, 403)
	res, _ := ui.request(t, "POST", "/auth/login", signIn, nil, headers, 200)
	cookie := res.Cookies()[0]
	ui.request(t, "GET", "/downloads/lan-steward.apk", "", cookie, nil, 200)
	ui.request(t, "GET", "/auth/session", "", cookie, http.Header{"Sec-Fetch-Site": {"cross-site"}}, 403)
	open("192.168.10.9").request(t, "GET", "/", "", nil, nil, 200)
	open("192.168.79.4").request(t, "GET", "/", "", cookie, http.Header{"X-Forwarded-For": {phone}}, 403)
	ui.request(t, "POST", "/auth/logout", "{}", cookie, headers, 200)
	for _, bad := range []string{"192.168.79.0/24", "0.0.0.0", "192.0.2.3", "127.0.0.1", "192.168.79.3,192.168.79.4"} {
		cfg.vpnIP = bad
		if _, err := newConsole(cfg); err == nil {
			t.Fatal("accepted invalid VPN address")
		}
	}
}
