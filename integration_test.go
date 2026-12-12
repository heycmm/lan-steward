package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lansteward/internal/gateway"
)

func seed() snapshot {
	data, err := bundled()
	if err != nil {
		panic(err)
	}
	return subscriptionSnapshot(data, "内置签名快照", time.Time{})
}

func TestReviewAndDeviceIsolation(t *testing.T) {
	idx, err := compile(seed(), map[string]string{"stream.example.org": "腾讯视频"})
	if err != nil {
		t.Fatal(err)
	}
	clients := []string{"192.0.2.42", "192.0.2.43"}
	s := &service{cfg: settings{Config: gateway.Config{Clients: clients}, Budget: 150}, index: idx, paused: make(map[scope]time.Time)}
	s.sample()
	review := s.summary(clients[0], time.Now())
	if !review[0].High || review[0].Category != "休闲娱乐" || len(review[0].Apps) < 5 {
		t.Fatalf("unexpected classification: %+v", review[0])
	}
	handler := s.handler()
	sendAction := func(action, origin string) int {
		req := httptest.NewRequest(http.MethodPost, "http://"+console+"/api/policy", strings.NewReader(`{"client":"192.0.2.42","category":"休闲娱乐","action":"`+action+`","version":"`+idx.version+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LAN-Steward", "1")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}
	name := "www.bilibili.com"
	if sendAction("pause", "https://other.example") != 403 || s.decide(clients[0], name) {
		t.Fatal("unconfirmed action changed policy")
	}
	if sendAction("pause", "http://"+console) != 200 {
		t.Fatal("failed to pause")
	}
	for _, domain := range []string{name, "bilibili.com", "stream.example.org"} {
		if !s.decide(clients[0], domain) || s.decide(clients[1], domain) {
			t.Fatal("policy isolation failed")
		}
	}
	for _, domain := range []string{"notbilibili.com", "www.stream.example.org", "zhihu.com"} {
		if s.decide(clients[0], domain) {
			t.Fatal("unrelated domain denied")
		}
	}
	if sendAction("resume", "http://"+console) != 200 || s.decide(clients[0], name) {
		t.Fatal("failed to resume")
	}
	if err := s.change(scope{clients[0], "休闲娱乐"}, "pause", idx.version, time.Now().Add(-31*time.Minute)); err != nil || s.decide(clients[0], name) {
		t.Fatal("expired pause was enforced")
	}
}
