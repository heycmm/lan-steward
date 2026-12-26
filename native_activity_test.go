package main

import (
	"reflect"
	"strings"
	"testing"

	"lansteward/internal/ikuai"
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

func nativeTestAllowance() allowance {
	return allowance{
		MAC: "02:00:00:00:00:10",
		Policy: quota.Policy{ID: "native", Enabled: true, Clients: []string{"192.0.2.10", "192.0.2.11"},
			Apps: []string{"Group", "Video"}, Clock: quota.ClockTraffic, ThresholdBPS: 100,
			DailySeconds: 3600, SessionSeconds: 300, RestSeconds: 600, VideoApp: "Video", VideoGapSeconds: 90},
	}
}

func TestNativeCounterScope(t *testing.T) {
	p := nativeTestAllowance()
	names := []string{"video", " Media ", "News"}
	first := ikuai.ClientSnapshot{Online: true, OnlineSince: 900, Apps: []ikuai.ClientApp{
		{ID: 0, Name: "Video", Total: 0}, {ID: 1, Name: "Video", Level1: "Media", Total: 100000},
		{ID: 2, Name: "Reader", Level2: "News", Total: 60}, {ID: 3, Name: "Radio", Level1: "Media", Total: 0},
		{ID: 4, Name: "Other", Total: 0}, {ID: 5, Name: "Video", Total: 888},
	}}
	second := ikuai.ClientSnapshot{Online: true, OnlineSince: 900, Apps: []ikuai.ClientApp{
		{ID: 0, Name: "Video", Total: 1000000}, {ID: 2, Name: "Reader", Level2: "News", Total: 110},
		{ID: 3, Name: "Radio", Level1: "Media", Total: 60}, {ID: 1, Name: "Video", Level1: "Media", Total: 100030},
		{ID: 5, Name: "Video", Total: 2}, {ID: 6, Name: "Video", Total: 1000000},
		{ID: 4, Name: "Other", Total: 1000000}, {ID: 1, Name: "Video", Level1: "Media", Total: 100030},
	}}
	base, live := nativeSample(p, usage.NewScope(names).Measure(ikuai.ClientSnapshot{}, first, p.Policy.VideoApp), 1000, activity{})
	if base.State.Used != 0 || base.State.LastSample != 1000 || live.Bytes != 0 {
		t.Fatal("first sample must establish only a baseline")
	}
	got, live := nativeSample(base, usage.NewScope(names).Measure(first, second, p.Policy.VideoApp), 1001, live)
	want := []contribution{{"Radio", 60, "ikuai"}, {"Reader", 50, "ikuai"}, {"Video", 30, "ikuai"}}
	if got.State.Used != 1 || got.State.SessionUsed != 1 || live.Bytes != 140 || !reflect.DeepEqual(live.Apps, want) {
		t.Fatal("concurrent selectors, apps, IDs and addresses must share a single second")
	}
	if !reflect.DeepEqual(got.Policy, nativeTestAllowance().Policy) || got.MAC != p.MAC || live.anchor != 0 {
		t.Fatal("policy, MAC and video evidence must survive conversion correctly")
	}
	again, dup := nativeSample(got, usage.NewScope(names).Measure(first, second, p.Policy.VideoApp), 1001, live)
	if !reflect.DeepEqual(again, got) || !reflect.DeepEqual(dup, live) {
		t.Fatal("duplicate sample was charged")
	}
}

func TestNativePlaybackContinuity(t *testing.T) {
	for _, mode := range []string{"steady", "reset", "missing", "new session", "offline", "time gap", "id reuse"} {
		t.Run(mode, func(t *testing.T) {
			p := nativeTestAllowance()
			const chunk int64 = 100000
			snapshot := func(total int64) ikuai.ClientSnapshot {
				return ikuai.ClientSnapshot{
					Online: true, OnlineSince: 900, Apps: []ikuai.ClientApp{{ID: 77, Name: "Video", Total: total}},
				}
			}
			var prev ikuai.ClientSnapshot
			var live activity
			values := []ikuai.ClientSnapshot{snapshot(0), snapshot(chunk), snapshot(chunk), snapshot(chunk), snapshot(2 * chunk)}
			switch mode {
			case "reset":
				values[2], values[3] = snapshot(0), snapshot(0)
			case "missing":
				values[2].Apps = []ikuai.ClientApp{}
			case "new session":
				for i := 2; i < len(values); i++ {
					values[i].OnlineSince = 1002
				}
			case "offline":
				values[2] = ikuai.ClientSnapshot{}
			case "id reuse":
				values[2].Apps[0].Name = "Other"
			}
			for i, v := range values {
				now := 1000 + int64(i)
				if mode == "time gap" && i >= 2 {
					now++
				}
				p, live = nativeSample(p, usage.NewScope([]string{"Video"}).Measure(prev, v, p.Policy.VideoApp), now, live)
				prev = v
			}
			if mode == "steady" {
				if p.State.Used != 4 || p.State.EstimatedToday != 2 || live.LastEstimate != 2 || !strings.HasSuffix(live.History, "1ee1") {
					t.Fatal("expected exactly two retrospective seconds")
				}
			} else if p.State.Used != 2 || p.State.EstimatedToday != 0 || live.LastEstimate != 0 {
				t.Fatal("an interrupted video interval must never receive retrospective credit")
			}
		})
	}
}

func TestNativePlaybackRequiresFreshDownload(t *testing.T) {
	for _, tc := range []struct {
		name    string
		deltas  []int64
		missing int
		charged int64
	}{
		{"keepalive after prefetch", []int64{1 << 20, 0, 0, 0, 512}, -1, 2},
		{"keepalive after throttled download", []int64{44 << 10, 44 << 10, 44 << 10, 0, 512}, -1, 4},
		{"removed and reappearing counter", []int64{48 << 10, 48 << 10, 0, 0, 48 << 10, 0, 1 << 20}, 2, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := measureTrial(t, trialFrame(), 1000, trialSnapshot(0, 0))
			var total int64
			for i, delta := range tc.deltas {
				total += delta
				s := trialSnapshot(total, 0)
				if i == tc.missing {
					s.Apps = s.Apps[1:]
				}
				f = measureTrial(t, f, 1001+int64(i), s)
			}
			if f.item.State.Used != tc.charged || f.item.State.EstimatedToday != 0 {
				t.Fatalf("reused old video evidence: %+v", f.item.State)
			}
		})
	}
}

func TestNativeSampleChargesSkippedInterval(t *testing.T) {
	p := nativeTestAllowance()
	p.Policy.VideoApp, p.Policy.VideoGapSeconds = "", 0
	p.Policy.DailySeconds, p.Policy.SessionSeconds = 3600, 0
	p.Policy.ThresholdBPS = 1024
	scope := usage.NewScope([]string{"Video"})
	snapshot := func(device, video int64) ikuai.ClientSnapshot {
		return ikuai.ClientSnapshot{Online: true, OnlineSince: 900, DeviceValid: true, DeviceBytes: device,
			Apps: []ikuai.ClientApp{{ID: 7, Name: "Video", Total: video}}}
	}
	base, live := nativeSample(p, scope.Measure(ikuai.ClientSnapshot{}, snapshot(0, 0), ""), 1000, activity{})
	skipped, live := nativeSample(base, scope.Measure(snapshot(0, 0), snapshot(200000, 200000), ""), 1002, live)
	if skipped.State.Used != 2 || skipped.State.Gaps != 0 || skipped.State.LastSample != 1002 {
		t.Fatalf("two-second cumulative delta was not charged: %+v", skipped.State)
	}
	long, _ := nativeSample(skipped, scope.Measure(snapshot(200000, 200000), snapshot(800000, 800000), ""), 1006, live)
	if long.State.Used != 2 || long.State.Gaps != 1 {
		t.Fatalf("overlong interval was not treated as a gap: %+v", long.State)
	}
}

func TestNativePlaybackDoesNotCrossDailyReset(t *testing.T) {
	p := nativeTestAllowance()
	var live activity
	var prev ikuai.ClientSnapshot
	const midnight = int64(16 * 3600)
	for i, bytes := range []int64{0, 100000, 100000, 100000, 200000} {
		at := midnight - 3 + int64(i)
		sample := ikuai.ClientSnapshot{Online: true, OnlineSince: 100, Apps: []ikuai.ClientApp{{ID: 7, Name: "Video", Total: bytes}}}
		p.State = quota.Tick(p.Policy, p.State, at)
		p, live = nativeSample(p, usage.NewScope([]string{"Video"}).Measure(prev, sample, p.Policy.VideoApp), at, live)
		prev = sample
	}
	if p.State.Used != 1 || p.State.EstimatedToday != 0 || p.State.EstimatedSession != 0 || live.LastEstimate != 0 {
		t.Fatal("a pre-midnight interval leaked into the next allowance")
	}
}
