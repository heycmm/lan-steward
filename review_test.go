package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/ikuai"
)

func TestCandidateReviewLifecycle(t *testing.T) {
	t.Chdir(t.TempDir())
	idx, err := compile(seed(), nil)
	if err != nil {
		t.Fatal(err)
	}
	const client, host, name = "192.0.2.42", "edge.qq.com", "腾讯视频"
	s := &service{
		cfg:    settings{Config: gateway.Config{Clients: []string{client}}},
		index:  idx,
		paused: make(map[scope]time.Time),
	}
	s.stage([]ikuai.Candidate{{Name: name, Domain: host, Count: 4}}, time.Now())
	handler := s.handler()
	request := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://"+console+"/api/reviews"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LAN-Steward", "1")
		req.Header.Set("Origin", "http://"+console)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s /api/reviews%s: got %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	type item struct{ Key, Domain, Name string }
	type queue struct{ Pending, Approved []item }
	list := func() queue {
		t.Helper()
		var q queue
		if err := json.NewDecoder(request(http.MethodGet, "", "", 200).Body).Decode(&q); err != nil {
			t.Fatal(err)
		}
		return q
	}
	checkMapping := func(want string) {
		t.Helper()
		restored, err := readIndex(nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, current := range []*index{s.index, restored} {
			if current.match(host).Name != want || current.match("sub."+host).Name != "" || current.match("v.qq.com").Name != name {
				t.Fatal("review changed the wrong domain or failed to persist")
			}
		}
	}

	q := list()
	if len(q.Pending) != 1 || len(q.Approved) != 0 || q.Pending[0].Key == "" || q.Pending[0].Domain != host || q.Pending[0].Name != name {
		t.Fatal("expected one identified candidate awaiting review")
	}
	key := q.Pending[0].Key
	approve := fmt.Sprintf(`{"key":%q}`, key)
	request(http.MethodPost, "/approve", fmt.Sprintf(`{"key":%q,"domain":"v.qq.com"}`, key), 400)
	category := scope{client, "休闲娱乐"}
	if err := s.change(category, "pause", idx.version, time.Now()); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/approve", approve, 409)
	checkMapping("")
	if err := s.change(category, "resume", "", time.Now()); err != nil {
		t.Fatal(err)
	}

	request(http.MethodPost, "/approve", approve, 200)
	request(http.MethodPost, "/approve", approve, 409)
	if _, err := os.Stat(".state/reviewed.json"); err != nil {
		t.Fatal(err)
	}
	checkMapping(name)
	if err := s.change(category, "pause", idx.version, time.Now()); err == nil {
		t.Fatal("stale pause request broadened its scope")
	}
	q = list()
	if len(q.Pending) != 0 || len(q.Approved) != 1 || q.Approved[0].Key == "" || q.Approved[0].Domain != host || q.Approved[0].Name != name {
		t.Fatal("approval did not move the candidate to the approved list")
	}
	revoke := fmt.Sprintf(`{"key":%q}`, q.Approved[0].Key)
	if err := os.Rename(reviewedFile, reviewedFile+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(reviewedFile, 0700); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/revoke", revoke, 500)
	if s.index.match(host).Name != name || len(list().Approved) != 1 {
		t.Fatal("failed save changed active mapping")
	}
	if err := os.Remove(reviewedFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(reviewedFile+".saved", reviewedFile); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/revoke", revoke, 200)
	request(http.MethodPost, "/revoke", revoke, 409)
	checkMapping("")
	s.stage([]ikuai.Candidate{{Name: name, Domain: host, Count: 4}}, time.Now().Add(-16*time.Minute))
	stale := s.queue.Pending[0].Key
	request(http.MethodPost, "/approve", fmt.Sprintf(`{"key":%q}`, stale), 409)
	if len(list().Approved) != 0 {
		t.Fatal("revoked mapping is still approved")
	}
}
