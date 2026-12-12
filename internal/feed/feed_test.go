package feed

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func sample() Payload {
	return Payload{Schema: 1, Revision: 2, Rules: []Rule{
		{Name: "平台", Category: "工具", Suffix: []string{"synthetic.com.cn", "cdn.synthetic.com.cn"}},
		{Name: "视频", Category: "娱乐", Suffix: []string{"tv.synthetic.com.cn"}, Exact: []string{"one.synthetic.com.cn"}},
	}}
}

func TestSignedUpdates(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := Sign(sample(), priv)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := json.Marshal(first.Payload)
	if err != nil || first.Signature != base64.StdEncoding.EncodeToString(ed25519.Sign(priv, canonical)) {
		t.Fatal("wrong signature encoding")
	}
	encoded, err := json.MarshalIndent(first, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Decode(encoded)
	if err != nil || Verify(doc, pub, &first) != nil {
		t.Fatalf("failed to verify signed round trip: %v", err)
	}
	doc.Rules[1].Category = "changed"
	if Verify(doc, pub, nil) == nil {
		t.Fatal("accepted tampered payload")
	}
	replacement, err := Sign(doc.Payload, priv)
	if err != nil || Verify(replacement, pub, &first) == nil {
		t.Fatal("same revision changed")
	}
	doc.Revision++
	next, err := Sign(doc.Payload, priv)
	if err != nil || Verify(next, pub, &first) != nil || Verify(first, pub, &next) == nil {
		t.Fatal("wrong revision ordering")
	}
	for _, malformed := range [][]byte{
		bytes.Replace(encoded, []byte(`"schema"`), []byte(`"schema":1,"schema"`), 1),
		bytes.Replace(encoded, []byte(`"name"`), []byte(`"Name"`), 1),
		bytes.Replace(encoded, []byte(`"name"`), []byte(`"extra":1,"name"`), 1),
		append(bytes.Clone(encoded), '0'),
	} {
		if _, err := Decode(malformed); err == nil {
			t.Fatal("accepted malformed feed")
		}
	}
}

func TestRejectBadRules(t *testing.T) {
	for _, host := range []string{"*", "*.synthetic.com", "synthetic.com.", "UPPER.com", "1.2.3.4", "foo.local", "foo.example.com", "github.io", "com.cn", "foo.unregisteredinternal", "xx.co.uk/path", "host.com:443"} {
		if ValidDomain(host) {
			t.Error("accepted noncanonical or reserved test domain")
		}
	}
	for _, change := range []Rule{
		{Name: "平台", Category: "重复", Suffix: []string{"extra.com"}},
		{Name: "其他", Category: "冲突", Exact: []string{"synthetic.com.cn"}},
		{Name: "无域名", Category: "空"},
	} {
		p := sample()
		p.Rules = append(p.Rules, change)
		if err := validate(p); err == nil {
			t.Fatal("accepted invalid rule")
		}
	}
}

func TestHTTPSFeed(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Sign(sample(), priv)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if err := json.NewEncoder(w).Encode(doc); err != nil {
				t.Error(err)
			}
		case "/redirect":
			http.Redirect(w, r, "/feed", http.StatusFound)
		case "/large":
			w.Header().Set("Content-Length", "5000000")
			w.WriteHeader(http.StatusOK)
		default:
			t.Error("unexpected path")
		}
	}))
	defer server.Close()
	rt := server.Client().Transport
	got, err := fetch(context.Background(), server.URL+"/feed", rt)
	if err != nil || Verify(got, pub, nil) != nil {
		t.Fatalf("failed TLS fetch: %v", err)
	}
	for _, url := range []string{server.URL + "/large", server.URL + "/redirect", strings.Replace(server.URL, "https:", "http:", 1) + "/feed"} {
		if _, err := fetch(context.Background(), url, rt); err == nil {
			t.Fatal("expected transport rejection")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected redirects or retries")
	}
}
