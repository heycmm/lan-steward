package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrivateSummary(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "st.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Method != "GET" {
			t.Error("Unexpected HTTP request")
		}
		switch r.URL.Path {
		case "/api/state":
			who := r.URL.Query().Get("client")
			if who == "" {
				who = "192.0.2.1"
			}
			fmt.Fprintf(w, `{"gateway_revision":"0123456789abcdef0123456789abcdef01234567","client":"%s","clients":["192.0.2.1","192.0.2.2"],"rows":[{"queries":70,"refused":4,"category":"SECRET_HOSTNAME"}]}`, who)
		case "/api/quotas":
			fmt.Fprint(w, `{"mode":"gateway","meter":"packet","healthy":true,"last_sample":1980000000,"error":"SECRET_CONFIG","policies":[{"policy":{"apps":["SECRET_APP"],"enabled":true,"daily_seconds":7200,"session_seconds":90,"clock":"elapsed"},"state":{"used":85,"deadline":1980000123,"gaps":2},"reason":""},{"policy":{"enabled":true},"state":{"rest_until":1980000050},"reason":"rest","confirmed":true}]}`)
		case "/api/updates":
			fmt.Fprint(w, `{"managed":true,"revision":2026121201,"jobs":[{"id":"subscribe","enabled":true,"status":"success","message":"SECRET_TOKEN"}]}`)
		default:
			http.Error(w, "SECRET_FAILURE", 503)
		}
	})}
	go server.Serve(ln)
	t.Cleanup(func() { server.Close() })
	c := client(socket)
	defer c.CloseIdleConnections()
	s, err := collect(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	s.at = time.Unix(1980000005, 0).In(beijing)
	old := snapshot{dns: counters{130, 3}, at: s.at.Add(-time.Minute)}
	if !strings.Contains(summary(s, old), "计数重置") {
		t.Fatal("midnight delta not reset")
	}
	old.at = s.at.Add(-time.Second)
	line := summary(s, old)
	t.Log(line)
	if !strings.Contains(line, " | 网关版本 0123456789ab | ") {
		t.Fatal("missing gateway build")
	}
	for _, invalid := range []string{"", "0123456789ab", "0123456789ab\nSECRET"} {
		s.gatewayRevision = invalid
		if text := summary(s, old); !strings.Contains(text, "网关版本 未标记") || strings.Contains(text, "SECRET") {
			t.Fatal("invalid build in log")
		}
	}
	for _, token := range []string{"DNS 今日总数 140", "新增 10", "拦截 8", "00:01:25/02:00:00", "分段倒计时 00:01:58", "休息剩余 00:00:45", "距采样 5 秒", "缺口 2 次", "版本 2026121201", "订阅 成功"} {
		if !strings.Contains(line, token) {
			t.Error("Missing", token)
		}
	}
	if strings.Contains(line, "SECRET") || strings.Contains(line, "192.0.2.") || strings.ContainsAny(line, "\r\n") {
		t.Fatal("unsafe text")
	}
	_, err = get[state](context.Background(), c, "failure?client=SECRET")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatal("unsafe HTTP failure")
	}
}
func TestEffectiveBalances(t *testing.T) {
	const data = `{"server_time":1798473560,"policies":[
		{"policy":{"enabled":true,"daily_seconds":10800,"session_seconds":1800,"clock":"traffic"},
		 "state":{"used":13291,"session_used":0},
		 "time_plan":{"daily_seconds":14400,"daily_remaining_seconds":1109,"daily_bonus_seconds":3600,"session_seconds":1800,"bonus_seconds":3600}},
		{"policy":{"enabled":true,"daily_seconds":10800,"session_seconds":1800,"clock":"traffic"},
		 "state":{"used":600,"session_used":120},
		 "time_plan":{"daily_seconds":10200,"daily_remaining_seconds":9600,"daily_bonus_seconds":600,"penalty_seconds":1200,"bonus_seconds":900,
		 "session_seconds":2100,"session_bonus_seconds":300,"tomorrow_penalty_seconds":1800,"tomorrow_daily_seconds":9000}},
		{"policy":{"enabled":true,"daily_seconds":10800},"state":{"used":650},"reason":"daily","confirmed":true,
		 "time_plan":{"daily_seconds":0,"daily_remaining_seconds":0,"penalty_seconds":10800}},
		{"policy":{"enabled":true,"daily_seconds":0,"session_seconds":600,"clock":"traffic"},"state":{"used":60},
		 "time_plan":{"daily_seconds":0,"session_seconds":600,"bonus_seconds":300}}
	]}`
	var q quotas
	if err := json.Unmarshal([]byte(data), &q); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(q.ServerTime, 0).In(beijing)
	for i, expected := range []string{
		"今日活跃 03:41:31/04:00:00 · 全天剩余 00:18:29 · 全天加时 +01:00:00 · 本段活跃 00:00:00/00:30:00",
		"今日活跃 00:10:00/02:50:00 · 全天剩余 02:40:00 · 全天加时 +00:10:00 · 今日扣时 -00:20:00 · 本段加时 +00:05:00 · 明日扣时 -00:30:00，总额 02:30:00 · 本段活跃 00:02:00/00:35:00",
		"今日活跃 00:10:50/00:00:00 · 全天剩余 00:00:00 · 今日扣时 -03:00:00 · 每日上限已到，重置倒计时 00:00:40",
		"今日活跃 00:01:00/不限 · 本段活跃 00:00:00/00:10:00",
	} {
		if got := usage(q.Policies[i], now); !strings.HasPrefix(got, expected) {
			t.Errorf("policy %d: got %q, want prefix %q", i, got, expected)
		}
	}
}

func TestNativeMeterSummary(t *testing.T) {
	var s snapshot
	if err := json.Unmarshal([]byte(`{"meter":"off","healthy":true,"policies":[{"native":{"ready":true,"confirmed":true}}]}`), &s.q); err != nil {
		t.Fatal(err)
	}
	if line := summary(s, snapshot{}); !strings.HasPrefix(line, "计量 爱快正常") {
		t.Fatal(line)
	}
	s.q.Policies[0].Native.Ready = false
	if line := summary(s, snapshot{}); !strings.HasPrefix(line, "计量 爱快待核对") {
		t.Fatal(line)
	}
	s.q.Policies[0].Native = nil
	if line := summary(s, snapshot{}); !strings.HasPrefix(line, "计量 已关闭") {
		t.Fatal(line)
	}
}

func TestRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lan-steward.log")
	for _, s := range []string{"a", "b", "c", "d"} {
		if err := appendLog(path, strings.Repeat(s, maxSize)); err != nil {
			t.Fatal(err)
		}
	}
	for suffix, s := range map[string]string{"": "d", ".1": "c", ".2": "b"} {
		data, err := os.ReadFile(path + suffix)
		if err != nil || len(data) != maxSize || string(data[0]) != s {
			t.Fatal("retention failure")
		}
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Fatal("unexpected archive")
	}
	if err := appendLog(filepath.Join(path, "wrong"), "fail"); err == nil {
		t.Fatal("expected write failure")
	}
}
