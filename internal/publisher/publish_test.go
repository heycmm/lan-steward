package publisher

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"lansteward/internal/feed"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPublishLifecycle(t *testing.T) {
	copy, err := os.ReadFile("../feed/public-key.pem")
	if err != nil || !bytes.Equal(copy, pinned) {
		t.Fatal("publisher must match the feed trust anchor")
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	archive := fixtureArchive(t)
	apps := []byte(`[{"name":"sample","category":"media","files":["first"]}]`)
	prior, err := generate(archive, apps, key, nil, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"public-key.pem": prior.public, "applications.json": apps, "LICENSE-V2FLY": license, "rules.json": prior.rules}
	parent, base, tree, commit, upstream := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40), strings.Repeat("e", 40)
	head := parent
	var staged []treeFile
	writes := 0
	g := connect(fakeTransport(func(req *http.Request) (*http.Response, error) {
		url := req.URL.String()
		if req.URL.Host == "api.github.com" && req.Header.Get("Authorization") != "Bearer synthetic" {
			t.Fatal("missing API authentication")
		}
		if req.URL.Host != "api.github.com" && req.Header.Get("Authorization") != "" {
			t.Fatal("credential left the fixed GitHub API origin")
		}
		out := func(code int, data []byte) (*http.Response, error) {
			return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(data)), Header: http.Header{}, Request: req}, nil
		}
		if req.Method != "GET" {
			writes++
		}
		switch {
		case url == gitData+"ref/heads/main":
			return out(200, []byte(fmt.Sprintf(`{"object":{"sha":%q}}`, head)))
		case strings.HasPrefix(url, repository+"contents/"):
			if req.URL.Query().Get("ref") != head {
				t.Fatal("read not pinned to head")
			}
			file := strings.TrimPrefix(req.URL.Path, "/repos/heycmm/lan-steward-rules/contents/")
			data, ok := files[file]
			if !ok {
				t.Fatal("unexpected file requested")
			}
			return out(200, data)
		case url == master:
			return out(200, []byte(fmt.Sprintf(`{"sha":%q}`, upstream)))
		case url == archiveURL+upstream:
			return out(200, archive)
		case url == gitData+"commits/"+parent:
			return out(200, []byte(fmt.Sprintf(`{"sha":%q,"tree":{"sha":%q}}`, head, base)))
		case req.Method == "POST" && url == gitData+"trees":
			var obj struct {
				Base string `json:"base_tree"`
				Tree []treeFile
			}
			if json.NewDecoder(req.Body).Decode(&obj) != nil || obj.Base != base || len(obj.Tree) != 2 || obj.Tree[0].Path != "rules.json" || obj.Tree[1].Path != "source.json" {
				t.Fatal("invalid update scope")
			}
			staged = obj.Tree
			return out(201, []byte(fmt.Sprintf(`{"sha":%q}`, tree)))
		case req.Method == "POST" && url == gitData+"commits":
			var obj struct {
				Tree    string
				Parents []string
			}
			if json.NewDecoder(req.Body).Decode(&obj) != nil || obj.Tree != tree || len(obj.Parents) != 1 || obj.Parents[0] != parent {
				t.Fatal("invalid ancestry")
			}
			return out(201, []byte(fmt.Sprintf(`{"sha":%q}`, commit)))
		case req.Method == "PATCH" && url == gitData+"refs/heads/main":
			var obj struct {
				SHA   string
				Force *bool
			}
			if json.NewDecoder(req.Body).Decode(&obj) != nil || obj.Force == nil || *obj.Force || obj.SHA != commit {
				t.Fatal("unexpected ref update")
			}
			head = commit
			for _, f := range staged {
				files[f.Path] = []byte(f.Content)
			}
			return out(200, []byte(fmt.Sprintf(`{"object":{"sha":%q}}`, commit)))
		default:
			t.Fatal("unexpected network target")
			return nil, nil
		}
	}), "synthetic")
	for range 2 {
		rev, err := publish(context.Background(), g, key, prior.public, apps, now)
		if err != nil || rev != 2026040201 || writes != 3 {
			t.Fatalf("publication: %v, revision %d, writes %d", err, rev, writes)
		}
	}
	doc, err := feed.Decode(files["rules.json"])
	if err != nil || feed.Verify(doc, key.Public().(ed25519.PublicKey), &prior.doc) != nil {
		t.Fatal("invalid published signature")
	}
	src, err := metadata(upstream, doc, files["rules.json"])
	if err != nil || !bytes.Equal(src, files["source.json"]) {
		t.Fatal("source metadata mismatch")
	}
	files["rules.json"] = bytes.Replace(files["rules.json"], []byte("media"), []byte("altered"), 1)
	if _, err := publish(context.Background(), g, key, prior.public, apps, now); err == nil || writes != 3 {
		t.Fatal("accepted tampered remote feed")
	}
}
