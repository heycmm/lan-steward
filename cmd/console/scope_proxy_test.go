package main

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestScopeProxyUsesDedicatedSocketAfterLogin(t *testing.T) {
	cfg := testConfig(t)
	const scope = "/api/rule-scope/migrated-42"
	const batch = "/api/blocks/batch"
	const ordinary = "/api/quotas/save"
	untrusted := http.Header{"Authorization": {"example"}, "X-Forwarded-For": {"192.0.2.1"}}
	large := `{"data":"` + strings.Repeat("a", 70000) + `"}`
	oversized := `{"data":"` + strings.Repeat("a", 256<<10) + `"}`
	for _, socket := range []string{cfg.socket, cfg.socket + ".rules"} {
		ln, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Forwarded-For") != "" ||
				r.URL.RawQuery != "" || r.Host != "127.0.0.1:8788" || r.Header.Get("Origin") != "http://127.0.0.1:8788" {
				t.Error("unexpected metadata forwarded to private socket")
			}
			if r.Method == http.MethodPost {
				b, err := io.ReadAll(r.Body)
				if err != nil || r.Header.Get("X-LAN-Steward") != "1" || string(b) != large {
					t.Error("invalid batch body or submission header")
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, socket); err != nil {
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
	}
	ui := openTestUI(t, cfg)
	t.Cleanup(ui.app.ruleTransport.CloseIdleConnections)
	ui.request(t, "GET", scope, "", nil, untrusted, 401)
	ui.request(t, "POST", scope, "{}", nil, untrusted, 401)
	res, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	cookie := res.Cookies()[0]
	ui.request(t, "POST", scope, "{}", cookie, http.Header{"Origin": {"https://cross-site.invalid"}}, 403)
	ui.request(t, "POST", scope, "{}", cookie, http.Header{"X-Lan-Steward": nil}, 403)
	ui.request(t, "GET", scope+"/extra", "", cookie, nil, 404)
	ui.request(t, "POST", ordinary, large, cookie, nil, 413)
	for _, target := range []string{scope, batch} {
		ui.request(t, "POST", target, oversized, cookie, nil, 413)
	}
	// Interleave both sockets to exercise keep-alive connection reuse.
	for _, tc := range []struct{ method, path, body, socket string }{
		{"GET", "/api/quotas", "", cfg.socket},
		{"GET", scope + "?ignore=1", "", cfg.socket + ".rules"},
		{"POST", batch, large, cfg.socket},
		{"POST", scope, large, cfg.socket + ".rules"},
	} {
		_, body := ui.request(t, tc.method, tc.path, tc.body, cookie, untrusted, 200)
		if string(body) != tc.socket {
			t.Fatalf("%s %s used wrong socket", tc.method, tc.path)
		}
	}
}
