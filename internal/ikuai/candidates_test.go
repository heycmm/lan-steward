package ikuai

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestCandidatesReviewPage(t *testing.T) {
	var rows []visit
	for _, host := range []string{
		"app.synthetic.com", "https://APP.synthetic.com./",
		"media.synthetic.com:443", "HTTPS://media.synthetic.com", "http://Media.Synthetic.com:80/",
		"shared.synthetic.com", "https://shared.synthetic.com/", "only-once.synthetic.com",
	} {
		rows = append(rows, visit{Name: "media", Host: host})
	}
	// A conflicting origin remains ambiguous even after more matching observations.
	rows = append(rows, visit{Name: "other", Host: "HTTP://SHARED.SYNTHETIC.COM.:8080/"})
	for range 2 {
		rows = append(rows, visit{Name: "media", Host: "shared.synthetic.com"})
		rows = append(rows, visit{Name: "skip", Host: "https://app.synthetic.com/private"})
	}
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/v4.0/log/url-visits?page=1&limit=500" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("unexpected visit request")
		}
		code := 0
		if err := json.NewEncoder(w).Encode(envelope{Code: &code, Results: results{Visits: rows}}); err != nil {
			t.Error(err)
		}
	})
	got, err := candidates(context.Background(), cfg, roots)
	want := []Candidate{{Name: "media", Domain: "media.synthetic.com", Count: 3}, {Name: "media", Domain: "app.synthetic.com", Count: 2}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("unexpected candidate list or gateway error")
	}
}

func TestNormalizeHost(t *testing.T) {
	for raw, expected := range map[string]string{
		"APP.synthetic.com.":           "app.synthetic.com",
		"foo.com:443":                  "foo.com",
		"foo.com.:1":                   "foo.com",
		"HTTPS://FoO.CoM.:65535/":      "foo.com",
		"http://shop.synthetic.com.cn": "shop.synthetic.com.cn",
		"https://project.github.io/":   "project.github.io",
	} {
		if host, ok := NormalizeHost(raw); !ok || host != expected {
			t.Error("rejected or changed synthetic test origin")
		}
	}
	for i, host := range []string{
		"", "::1", "[::1]", "198.51.100.1", "intranet", "app.local", "app.example.com", "router.home.arpa",
		"foo.test", "bad_.com", "-bad.com", "bad-.com", "safe.com/path", "user:pass@safe.com", "foo.com?token=x",
		"foo.com#", "foo.com?", "foo.com:0", "foo.com:", "foo.com:+80", "foo.com:65536", "foo.com:8.0", "foo.com:80:80",
		"co.uk", "com.cn", "github.io", "foo.privateunknown", "app.internal", "a..com", "foo.com..",
		"foo.com\\path", "foo.com%2F", "a%2Ecom", "foo.com:80?q", "foo.com:80#fragment", "*.foo.com", " foo.com", "foo.com\n",
		"Key.com", "中文.com", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 130) + "com",
	} {
		for _, raw := range []string{host, "https://" + host, "http://" + host + "/"} {
			if name, ok := NormalizeHost(raw); ok || name != "" {
				t.Errorf("accepted invalid host in synthetic case %d", i)
			}
		}
	}
	for i, raw := range []string{"ftp://foo.com", "//foo.com", "https:///foo.com", "https://foo.com//", "https://foo.com/?", "https://foo.com/#", "https://@foo.com", "https://foo.com/?q=1", "https://foo.com:80/./"} {
		if name, ok := NormalizeHost(raw); ok || name != "" {
			t.Errorf("accepted invalid origin in synthetic case %d", i)
		}
	}
}
