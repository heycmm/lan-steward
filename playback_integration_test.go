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

func TestVideoWindowedBurstCreditsCacheGap(t *testing.T) {
	const client, mac, movie = "192.0.2.20", "02:00:00:00:00:20", "Video"
	p := quota.Policy{ID: "throttled", Clients: []string{client}, Apps: []string{movie}, Enabled: true,
		Clock: quota.ClockTraffic, ThresholdBPS: 10, DailySeconds: 3600,
		VideoApp: movie, VideoGapSeconds: 20}
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	empty := observed{valid: true, macs: map[string]string{client: mac}}
	burst := func(bytes int64) observed {
		return observed{valid: true, macs: map[string]string{client: mac},
			payload: map[appKey]counts{{client, movie}: {connection: bytes}}}
	}
	now := int64(1797000000)
	item, live := allowance{Policy: p}, activity{}
	item, live = samplePolicy(item, empty, now, live)
	item, live = samplePolicy(item, burst(videoBurstBytes), now+1, live)
	for i := int64(2); i <= 5; i++ {
		item, live = samplePolicy(item, empty, now+i, live)
	}
	// Throttled loading below 64 KiB/s for four seconds: only the sliding
	// burst window can recognize it and bridge the earlier cache pause.
	for i := int64(6); i <= 9; i++ {
		item, live = samplePolicy(item, burst(40*1024), now+i, live)
	}
	if item.State.Used != 9 || item.State.EstimatedToday != 4 {
		t.Fatalf("throttled cache burst was not recognized across seconds: %+v", item.State)
	}
}

func TestFlowRetentionTracksConfiguredWindows(t *testing.T) {
	s := &service{usage: &usageState{}}
	if got := s.flowRetention(); got != flowRetentionBase {
		t.Fatalf("empty retention = %d, want %d", got, flowRetentionBase)
	}
	s.usage.items = []allowance{{Policy: quota.Policy{Enabled: true, VideoApp: "Video", VideoGapSeconds: 60}}}
	if got := s.flowRetention(); got != 120 {
		t.Fatalf("video retention = %d, want 120", got)
	}
	s.usage.items = []allowance{
		{Policy: quota.Policy{Enabled: true, VideoApp: "Video", VideoGapSeconds: 1000}},
		{Policy: quota.Policy{Enabled: true, Clock: quota.ClockTraffic, Apps: []string{"Video"}}},
	}
	s.usage.local = localPlan{sessionConfig: sessionConfig{Mode: sessionCompare}, window: 5}
	if got := s.flowRetention(); got != flowRetentionMax {
		t.Fatalf("bounded retention = %d, want %d", got, flowRetentionMax)
	}
	s.usage.items = []allowance{{Policy: quota.Policy{Enabled: true, Clock: quota.ClockTraffic, Apps: []string{"Video"}}}}
	if got := s.flowRetention(); got != sessionMaxWindow+flowRetentionSlack {
		t.Fatalf("local session retention = %d, want %d", got, sessionMaxWindow+flowRetentionSlack)
	}
}

func TestVideoFirstBaselineEvidenceAnchorsCacheGap(t *testing.T) {
	const client, mac, movie = "192.0.2.20", "02:00:00:00:00:20", "Video"
	p := quota.Policy{ID: "first", Clients: []string{client}, Apps: []string{movie}, Enabled: true,
		Clock: quota.ClockTraffic, ThresholdBPS: 10, DailySeconds: 3600,
		VideoApp: movie, VideoGapSeconds: 20}
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	empty := observed{valid: true, macs: map[string]string{client: mac}}
	burst := observed{valid: true, macs: map[string]string{client: mac},
		payload: map[appKey]counts{{client, movie}: {connection: videoBurstBytes}}}
	now := int64(1797000000)
	item, live := allowance{Policy: p}, activity{}
	item, live = samplePolicy(item, burst, now, live)
	if item.State.Used != 0 {
		t.Fatalf("first sample backfilled usage: %+v", item.State)
	}
	for i := int64(1); i <= 5; i++ {
		item, live = samplePolicy(item, empty, now+i, live)
	}
	item, live = samplePolicy(item, burst, now+6, live)
	if item.State.Used != 6 || item.State.EstimatedToday != 5 {
		t.Fatalf("first baseline video evidence did not anchor the cached gap: %+v", item.State)
	}
}

func TestVideoGapSurvivesShortDNSLease(t *testing.T) {
	const client, mac, movie, host, remote = "192.0.2.20", "02:00:00:00:00:20", "腾讯视频", "movie.video.example.org", "198.51.100.1"
	idx, err := compile(seed(), map[string]string{host: movie})
	if err != nil {
		t.Fatal(err)
	}
	s := &service{preview: true, cfg: settings{Config: gateway.Config{Clients: []string{client}}}, index: idx}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	q := s.usage
	q.mode, q.lan = "packet", netip.MustParsePrefix("192.0.2.9/24")
	p := quota.Policy{Clients: []string{client}, Apps: []string{movie}, Enabled: true, Clock: quota.ClockTraffic,
		ThresholdBPS: 10, DailySeconds: 3600, VideoApp: movie, VideoGapSeconds: 60}
	if err := s.commitEdit(quotaChange{action: "save", policy: p, until: 0}); err != nil {
		t.Fatal(err)
	}
	s.observe(client, host, netip.MustParseAddr(remote), 8)
	start := time.Now().Unix()
	if (start+8*3600)%86400 >= 86400-120 {
		start -= 120
	}
	burst := meter.Row{Pair: meter.Pair{Client: client, Remote: remote}, MAC: mac, Bytes: 128 * 1024}
	for i := int64(0); i <= 41; i++ {
		sample := meter.Sample{At: start + i, OK: true}
		if i == 1 || i == 41 {
			sample.Rows = []meter.Row{burst}
		}
		if err := s.advance(&sample, start+i); err != nil {
			t.Fatal(err)
		}
	}
	state := q.items[0].State
	if state.Used != 41 || state.EstimatedToday != 39 {
		t.Fatalf("video gap lost after short DNS lease expired: %+v", state)
	}
}

func TestVideoPendingDoesNotCrossMidnightAfterTick(t *testing.T) {
	const client, mac, movie = "192.0.2.20", "02:00:00:00:00:20", "Video"
	p := quota.Policy{ID: "video", Clients: []string{client}, Apps: []string{movie},
		Enabled: true, Clock: quota.ClockTraffic, ThresholdBPS: 10, DailySeconds: 3600,
		SessionSeconds: 1800, RestSeconds: 1800, VideoApp: movie, VideoGapSeconds: 120}
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	midnight := time.Date(2026, 5, 4, 16, 0, 0, 0, time.UTC).Unix()
	empty := observed{valid: true, macs: map[string]string{client: mac}}
	burst := observed{valid: true, macs: map[string]string{client: mac},
		payload: map[appKey]counts{{client, movie}: {connection: videoBurstBytes}}}
	item, live := allowance{Policy: p}, activity{}
	item, live = samplePolicy(item, empty, midnight-7, live)
	item, live = samplePolicy(item, burst, midnight-6, live)
	for at := midnight - 5; at < midnight; at++ {
		item, live = samplePolicy(item, empty, at, live)
	}
	if live.PendingSeconds != 5 || item.State.Used != 1 {
		t.Fatalf("pending setup failed: %+v %+v", item.State, live)
	}
	// The 1s timer Tick runs before the midnight batch.
	item.State = quota.Tick(p, item.State, midnight)
	item, live = samplePolicy(item, empty, midnight, live)
	item, live = samplePolicy(item, burst, midnight+1, live)
	if item.State.Used != 1 || item.State.EstimatedToday != 0 || item.State.EstimatedSession != 0 {
		t.Fatalf("pre-midnight pending seconds credited to the new day: %+v live=%+v", item.State, live)
	}
}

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
