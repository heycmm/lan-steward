package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"lansteward/internal/gateway"
)

func TestManualBlockBatch(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("STEWARD_OBSERVE_ONLY", "false")
	const first, other = "192.0.2.42", "192.0.2.43"
	idx, err := withReviews(seed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings{Config: gateway.Config{Clients: []string{first, other}}}
	s := &service{cfg: cfg, index: idx}
	for _, client := range cfg.Clients {
		if _, err := s.editBlocks(blockChange{Client: client, Version: idx.version, Block: []string{"腾讯视频"}}); err != nil {
			t.Fatal(err)
		}
	}
	h := s.handler()
	save := func(change blockChange, want int) {
		t.Helper()
		raw, err := json.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "http://"+console+"/api/blocks/batch", bytes.NewReader(raw))
		r.Header.Set("Origin", "http://"+console)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-LAN-Steward", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("batch HTTP %d, want %d: %s", w.Code, want, w.Body)
		}
		if want == 200 {
			var result struct{ Blocked []string }
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !slices.Equal(result.Blocked, s.blockedApps(first)) {
				t.Fatal("batch receipt differs from committed selection")
			}
		}
	}
	plan := blockChange{Client: first, Version: idx.version, Expected: []string{"腾讯视频"}, Block: []string{"哔哩哔哩动画", "小红书"}, Unblock: []string{"腾讯视频"}}
	invalid := plan
	invalid.Block = []string{"小红书", "unknown"}
	save(invalid, 400)
	invalid.Block = []string{"小红书", "小红书"}
	save(invalid, 400)
	stale := plan
	stale.Version = "old"
	save(stale, 409)
	s.native = []*nativeTimer{{nativeBinding: nativeBinding{Client: first}}}
	save(plan, 409)
	s.native = nil
	t.Setenv("STEWARD_OBSERVE_ONLY", "true")
	save(plan, 403)
	t.Setenv("STEWARD_OBSERVE_ONLY", "false")
	if !slices.Equal(s.blockedApps(first), plan.Expected) {
		t.Fatal("rejected batch had side effects")
	}
	save(plan, 200)
	save(plan, 409)
	s = &service{cfg: cfg, index: idx}
	if err := s.restoreBlocks(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.blockedApps(first), []string{"哔哩哔哩动画", "小红书"}) ||
		!slices.Equal(s.blockedApps(other), plan.Expected) ||
		!s.decide(first, "www.bilibili.com") || s.decide(first, "v.qq.com") || !s.decide(other, "v.qq.com") {
		t.Fatal("reloaded batch did not preserve independent client decisions")
	}
}
