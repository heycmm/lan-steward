package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/meter"
	"lansteward/internal/quota"
)

func TestQuotaPreviewLifecycle(t *testing.T) {
	t.Chdir(t.TempDir())
	const first, second = "192.0.2.42", "192.0.2.43"
	const host, other = "stream.example.org", "www.bilibili.com"
	const mac = "02:00:00:00:00:42"
	idx, err := compile(seed(), map[string]string{host: "腾讯视频"})
	if err != nil {
		t.Fatal(err)
	}
	clients := []string{first, second}
	s := &service{preview: true, cfg: settings{Config: gateway.Config{Clients: clients}}, index: idx}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	s.usage.mode, s.usage.lan = "packet", netip.MustParsePrefix("192.0.2.9/24")
	handler := s.handler()
	request := func(method, path string, body []byte) quotaView {
		t.Helper()
		req := httptest.NewRequest(method, "http://"+console+"/api/quotas"+path, bytes.NewReader(body))
		req.Header.Set("Origin", "http://"+console)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LAN-Steward", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: status %d: %s", method, path, w.Code, w.Body.String())
		}
		var view quotaView
		if err := json.NewDecoder(w.Body).Decode(&view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	p := quota.Policy{Clients: clients, Apps: []string{"腾讯视频"}, DailySeconds: 120,
		SessionSeconds: 30, RestSeconds: 20, Clock: quota.ClockElapsed, ThresholdBPS: 100, Enabled: true}
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	created := request(http.MethodPost, "/save", body)
	if created.Mode != "preview" || len(created.Policies) != 1 || created.Policies[0].Policy.ID == "" {
		t.Fatal("preview did not create a policy")
	}
	key := []byte(`{"id":"` + created.Policies[0].Policy.ID + `"}`)
	now := time.Now().Unix()
	if (now+8*3600)%86400 >= 86400-90 {
		now += 90 // Keep the synthetic samples on one Beijing calendar day.
	}
	active := netip.MustParseAddr("198.51.100.7")
	shared := netip.MustParseAddr("198.51.100.8")
	for _, client := range clients {
		s.observe(client, host, active, 300)
	}
	s.observe(first, host, shared, 300)
	s.observe(first, other, shared, 300)
	sample := func(at int64, rows ...meter.Row) quota.State {
		t.Helper()
		if err := s.advance(&meter.Sample{At: at, OK: true, Rows: rows}, at); err != nil {
			t.Fatal(err)
		}
		return s.usage.items[0].State
	}
	tick := func(at int64) quota.State {
		t.Helper()
		if err := s.advance(nil, at); err != nil {
			t.Fatal(err)
		}
		return s.usage.items[0].State
	}
	if s.decide(first, host) || sample(now).Deadline != 0 {
		t.Fatal("DNS alone started a countdown")
	}
	ambiguous := meter.Row{Pair: meter.Pair{Client: first, Remote: shared.String()}, MAC: mac, Bytes: 5000}
	if state := sample(now+5, ambiguous); state.Deadline != 0 || state.Used != 0 {
		t.Fatal("a shared destination was charged")
	}
	a := meter.Row{Pair: meter.Pair{Client: first, Remote: active.String()}, MAC: mac, Bytes: 250}
	b := meter.Row{Pair: meter.Pair{Client: second, Remote: active.String()}, MAC: mac, Bytes: 250}
	state := sample(now+10, a, b)
	if state.Used != 5 || state.Deadline != now+40 {
		t.Fatalf("two addresses on one device should share one active interval: %+v", state)
	}
	moved := a
	moved.MAC, moved.Bytes = "02:00:00:00:00:43", 5000
	if skipped := sample(now+15, moved); skipped.Used != 5 || skipped.Gaps != 1 || skipped.Deadline != state.Deadline {
		t.Fatalf("reassigned address changed usage: %+v", skipped)
	}
	if conflict := sample(now+20, a, moved); conflict.Used != 5 || !s.usage.items[0].Conflict {
		t.Fatal("two MACs sharing one address must pause accounting")
	}
	sample(now+25, a, b)
	if tick(state.Deadline-1).Used != 5 || s.decide(first, host) {
		t.Fatal("recovery backfilled the gap or blocked before the deadline")
	}
	rest := tick(state.Deadline)
	if rest.RestUntil != state.Deadline+p.RestSeconds || !s.decide(first, host) || !s.decide(second, host) || s.decide(first, other) {
		t.Fatalf("idle playback did not trigger the scoped break: %+v", rest)
	}
	if released := tick(rest.RestUntil); released.SessionUsed != 0 || released.Used != 5 || s.decide(first, host) {
		t.Fatalf("break did not release without resetting daily usage: %+v", released)
	}
	if got := request(http.MethodGet, "", nil); len(got.Policies) != 1 || got.Policies[0].State.Used != 5 {
		t.Fatal("quota API lost the active interval")
	}
	request(http.MethodPost, "/rest", key)
	if !s.decide(first, host) {
		t.Fatal("manual rest had no effect")
	}
	if got := request(http.MethodPost, "/delete", key); len(got.Policies) != 0 || s.decide(first, host) {
		t.Fatal("deletion did not release the policy")
	}
	if _, err := os.Stat(quotaFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview touched the persistent quota file")
	}
}
