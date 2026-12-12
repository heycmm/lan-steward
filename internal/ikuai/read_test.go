package ikuai

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func testGateway(t *testing.T, handler http.HandlerFunc) (Config, *x509.CertPool) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	cert := server.Certificate()
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return Config{BaseURL: server.URL, ServerName: cert.DNSNames[0], Token: "test-only"}, roots
}

func TestReadPages(t *testing.T) {
	var calls atomic.Int32
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if r.Method != http.MethodGet || r.URL.Path != summaryPath || r.URL.Query().Get("limit") != "500" ||
			r.Header.Get("Authorization") != "Bearer test-only" || r.TLS.ServerName == "" {
			t.Error("unexpected request method, path, limit, authorization or TLS name")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		id, ok := map[string]int{"1": 0, "2": 23}[page]
		if !ok {
			t.Error("unexpected page")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, `{"code":0,"results":{"proto3_day_total":2,"proto3_day":[{"appid":%d,"appname":"Example","appname_level2":"Media","appname_level1":"Video","total":10987654321}]}}`, id)
	})
	got, err := read(context.Background(), cfg, roots)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != 0 || got[1] != (Record{23, "Example", "Media", "Video", 10987654321}) || calls.Load() != 3 {
		t.Fatal("invalid paginated result or retry count")
	}
}

func TestReadRejectsRedirectAndIncompleteSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"redirect", "", "HTTP 302"},
		{"partial", `{"code":0,"results":{"proto3_day_total":1,"proto3_day":[]}}`, "incomplete summary"},
		{"api error", `{"code":42,"message":"private-data"}`, "API code 42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != summaryPath {
					t.Error("followed a redirect")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if tc.body == "" {
					http.Redirect(w, r, "/private-data", http.StatusFound)
					return
				}
				fmt.Fprint(w, tc.body)
			})
			got, err := read(context.Background(), cfg, roots)
			if got != nil || err == nil || !strings.Contains(err.Error(), tc.want) ||
				strings.Contains(err.Error(), "private-data") || strings.Contains(err.Error(), cfg.Token) {
				t.Fatal("expected a sanitized error and no partial result")
			}
		})
	}
}
