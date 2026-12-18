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
	const family = "~v[0-9]{1,4}(-[a-z0-9]{1,16}){0,3}-reading-video(cdn(on|[0-9]{1,4})?|-[ab])?.video.example.org"
	idx, err := compile(seed(), map[string]string{host: "腾讯视频", family: "腾讯视频"})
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
	if s.decide(first, host) || sample(now+8).Deadline != 0 {
		t.Fatal("DNS alone started a countdown")
	}
	ambiguous := meter.Row{Pair: meter.Pair{Client: first, Remote: shared.String()}, MAC: mac, Bytes: 5000}
	if state := sample(now+9, ambiguous); state.Deadline != 0 || state.Used != 0 {
		t.Fatal("a shared destination was charged")
	}
	a := meter.Row{Pair: meter.Pair{Client: first, Remote: active.String()}, MAC: mac, Bytes: 50}
	b := meter.Row{Pair: meter.Pair{Client: second, Remote: active.String()}, MAC: mac, Bytes: 50}
	state := sample(now+10, a, b)
	if state.Used != 1 || state.Deadline != now+40 {
		t.Fatalf("two addresses on one device should share one active interval: %+v", state)
	}
	moved := a
	moved.MAC, moved.Bytes = "02:00:00:00:00:43", 5000
	if skipped := sample(now+11, moved); skipped.Used != 1 || skipped.Gaps != 1 || skipped.Deadline != state.Deadline {
		t.Fatalf("reassigned address changed usage: %+v", skipped)
	}
	if conflict := sample(now+12, a, moved); conflict.Used != 1 || !s.usage.items[0].Conflict {
		t.Fatal("two MACs sharing one address must pause accounting")
	}
	sample(now+13, a, b)
	if tick(state.Deadline-1).Used != 1 || s.decide(first, host) {
		t.Fatal("recovery backfilled the gap or blocked before the deadline")
	}
	rest := tick(state.Deadline)
	if rest.RestUntil != state.Deadline+p.RestSeconds || !s.decide(first, host) || !s.decide(second, host) || s.decide(first, other) {
		t.Fatalf("idle playback did not trigger the scoped break: %+v", rest)
	}
	for _, rotated := range []string{"v34-reading-video.video.example.org", "v6-sz-a-reading-videocdn302.video.example.org", "v6-reading-video-b.video.example.org"} {
		if !s.decide(first, rotated) || !s.decide(second, rotated) {
			t.Fatal("rotated media hostname escaped the break")
		}
	}
	for _, allowed := range []string{"video.example.org", "n61-v-readingvideo.video.example.org", "sub.v6-reading-video.video.example.org", "v6-reading-video.video.example.org.evil.invalid", "v6-reading-video-other.video.example.org", "a.video.example.org"} {
		if s.decide(first, allowed) {
			t.Fatal("unrelated service blocked by a local label rule")
		}
	}
	if released := tick(rest.RestUntil); released.SessionUsed != 0 || released.Used != 1 || s.decide(first, host) || s.decide(first, "v34-reading-video.video.example.org") {
		t.Fatalf("break did not release without resetting daily usage: %+v", released)
	}
	if got := request(http.MethodGet, "", nil); len(got.Policies) != 1 || got.Policies[0].State.Used != 1 {
		t.Fatal("quota API lost the active interval")
	}
	manual := request(http.MethodPost, "/rest", key).Policies[0]
	if !s.decide(first, host) {
		t.Fatal("manual rest had no effect")
	}
	resume, err := json.Marshal(struct {
		ID    string `json:"id"`
		Until int64  `json:"rest_until"`
	}{manual.Policy.ID, manual.State.RestUntil})
	if err != nil {
		t.Fatal(err)
	}
	resumed := request(http.MethodPost, "/resume", resume).Policies[0]
	if resumed.State.Used != manual.State.Used || resumed.State.RestUntil != 0 || resumed.State.SessionUsed != 0 || resumed.State.Deadline != 0 || s.decide(first, host) {
		t.Fatal("explicit resume failed to preserve today's usage or release only the current break")
	}
	request(http.MethodPost, "/rest", key)
	if got := request(http.MethodPost, "/delete", key); len(got.Policies) != 0 || s.decide(first, host) {
		t.Fatal("deletion did not release the policy")
	}
	if _, err := os.Stat(quotaFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview touched the persistent quota file")
	}
}
