package main

import (
	"net/netip"
	"strings"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/meter"
	"lansteward/internal/quota"
)

func TestVideoContinuitySharesOneQuota(t *testing.T) {
	const client, mac = "192.0.2.20", "02:00:00:00:00:20"
	const movie, news = "腾讯视频", "知乎"
	idx, err := compile(seed(), map[string]string{"movie.video.example.org": movie, "reader.video.example.org": news})
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings{Config: gateway.Config{Clients: []string{client}}}
	s := &service{preview: true, cfg: cfg, index: idx}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	p := quota.Policy{ID: "video", Clients: cfg.Clients, Apps: []string{movie, news},
		Enabled: true, Clock: quota.ClockTraffic, ThresholdBPS: 10, DailySeconds: 3600,
		SessionSeconds: 1800, RestSeconds: 1800, VideoApp: movie, VideoGapSeconds: 120}
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	q := s.usage
	q.mode, q.lan = "packet", netip.MustParsePrefix("192.0.2.9/24")
	q.items = []allowance{{Policy: p}}
	s.observe(client, "movie.video.example.org", netip.MustParseAddr("198.51.100.1"), 300)
	s.observe(client, "reader.video.example.org", netip.MustParseAddr("198.51.100.2"), 300)
	// Two video bursts 76 seconds apart. Ten overlapping seconds have
	// already been counted for a different application in the same policy.
	start := time.Now().Unix()
	if (start+8*3600)%86400 >= 86400-240 {
		start -= 240
	}
	for i := int64(0); i <= 202; i++ {
		at := start + i
		data := meter.Sample{At: at, OK: true}
		var size int64
		remote := "198.51.100.1"
		switch {
		case i == 1 || i == 77 || i == 198 || i == 201:
			size = videoBurstBytes
		case i >= 10 && i < 20:
			remote = "198.51.100.2"
			size = videoBurstBytes
		case i == 65:
			size = 512
		case i == 199:
			data.OK = false
		}
		if size > 0 {
			data.Rows = []meter.Row{{Pair: meter.Pair{Client: client, Remote: remote}, MAC: mac, Bytes: size}}
		}
		if err := s.advance(&data, at); err != nil {
			t.Fatal(err)
		}
		a, v := q.activity[p.ID], q.items[0].State
		if i == 76 && (v.Used != 12 || a.PendingSeconds != 64 || v.EstimatedToday != 0) {
			t.Fatalf("charged while waiting: %+v, %+v", v, a)
		}
		if i == 77 && (v.Used != 77 || v.EstimatedToday != 64 || v.EstimatedSession != 64 || a.LastEstimate != 64 || strings.Count(a.History, "e") != 56) {
			t.Fatalf("double counted or missed a gap: %+v, %+v", v, a)
		}
		if i == 198 && (v.Used != 78 || v.EstimatedToday != 64) {
			t.Fatal("expired interval was billed")
		}
		if i == 202 && (v.Used != 79 || v.EstimatedToday != 64 || v.Gaps != 1) {
			t.Fatal("bridged an observation gap")
		}
	}
}
