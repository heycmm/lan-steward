package main

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"lansteward/internal/usage"
)

func trialFrame() nativeFrame {
	item := nativeTestAllowance()
	item.Policy.Clients = item.Policy.Clients[:1]
	item.Policy.ThresholdBPS, item.Policy.VideoGapSeconds = 10, 120
	item.Policy.SessionSeconds, item.Policy.DailySeconds = 1800, 12000
	return nativeFrame{item: item}
}

func trialSnapshot(video, other int64) usage.Snapshot {
	return usage.Snapshot{Online: true, OnlineSince: 700, DeviceValid: true, DeviceBytes: video + other,
		Apps: []usage.App{{ID: 77, Name: "Video", Total: video}, {ID: 78, Name: "Group", Total: other}}}
}

func measureTrial(t *testing.T, f nativeFrame, at int64, s usage.Snapshot) nativeFrame {
	t.Helper()
	plan := nativePlan{scope: usage.NewScope(f.item.Policy.Apps)}
	next, err := f.measure(plan, s, at)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func TestNativePollingReplay(t *testing.T) {
	origin := time.Unix(1000, 999500000)
	bursts := map[int64]int64{1: 100000, 61: 100000}
	for _, tc := range []struct {
		name                     string
		updates                  map[int64]int64
		skip, charged, estimated int64
	}{
		{"jitter", bursts, 0, 61, 2},
		{"lost tick", bursts, 2, 2, 2},
		{"single prefetch", map[int64]int64{1: 8 << 20}, 0, 1, 1},
		{"heartbeat", map[int64]int64{1: 80, 16: 80, 31: 80, 46: 80, 61: 80}, 0, 5, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := trialFrame()
			var next time.Time
			var total int64
			for i := int64(0); i <= 61; i++ {
				total += tc.updates[i]
				if i > 0 && i == tc.skip {
					continue
				}
				start := origin.Add(time.Duration(i) * time.Second)
				if i == 1 {
					start = start.Add(time.Millisecond)
				}
				slot, ok := nativeSlot(origin, start, next)
				if !ok || slot.Unix() != 1000+i {
					t.Fatalf("lost or shifted tick %d", i)
				}
				next = slot.Add(time.Second)
				if _, ok := nativeSlot(origin, start.Add(30*time.Millisecond), next); ok {
					t.Fatal("accepted duplicate tick")
				}
				f = measureTrial(t, f, slot.Unix(), trialSnapshot(total, 0))
			}
			v := f.meter.trial.view
			if f.item.State.Used != tc.charged || v.Charged != tc.charged || v.Estimated != tc.estimated ||
				(tc.skip > 0) != (v.Missing > 0) || (tc.name == "heartbeat" && (v.Periodic != 2 || v.Pending != 0)) {
				t.Fatal(f.item.State, v)
			}
			t.Logf("charged=%d trial=%d buffered=%d periodic=%d uncomparable=%d", v.Charged, v.Estimated, v.Buffered, v.Periodic, v.Missing)
		})
	}
}

func TestTrialConfirmationAndIsolation(t *testing.T) {
	base := measureTrial(t, trialFrame(), 1000, trialSnapshot(0, 0))
	first := measureTrial(t, base, 1001, trialSnapshot(8192, 8192))
	if first.meter.trial.view.Pending != 1 || first.meter.trial.view.Estimated != 0 {
		t.Fatal(first.meter.trial.view)
	}
	prior := *first.meter.trial.apps[77]
	second := measureTrial(t, first, 1002, trialSnapshot(16384, 16384))
	if v := second.meter.trial.view; v.Estimated != 2 || v.Pending != 0 || v.Votes <= v.Trees/2 {
		t.Fatal(v)
	}
	if *first.meter.trial.apps[77] != prior || !reflect.DeepEqual(second, measureTrial(t, second, 1002, usage.Snapshot{})) {
		t.Fatal("comparison changed previous frame or duplicate sample")
	}
	n := nativeTimer{meter: second.meter}
	view := n.status(1002).Trial
	if view == nil || *view != second.meter.trial.view || n.status(1002+86400).Trial != nil {
		t.Fatal("trial visibility")
	}
	view.Estimated = 0
	if n.meter.trial.view.Estimated != 2 {
		t.Fatal("exposed mutable meter")
	}
	interrupted := second.meter.interrupt("offline").trial
	if interrupted.apps != nil || interrupted.view.Estimated != 2 || interrupted.view.Pending != 0 {
		t.Fatal("interruption")
	}
}

func TestTrialPlaybackLimits(t *testing.T) {
	for _, mode := range []string{"steady", "reset", "reconnect", "unpaired", "batch", "midnight", "wrong ID", "gap", "overlap"} {
		t.Run(mode, func(t *testing.T) {
			f := trialFrame()
			base := int64(1000)
			if mode == "midnight" {
				base = 16*3600 - 5
			}
			original := f.item
			var live activity
			scope := usage.NewScope(f.item.Policy.Apps)
			var prev usage.Snapshot
			for i := int64(0); i <= 11; i++ {
				if mode == "gap" && i == 5 {
					continue
				}
				var video, other int64
				if i > 0 {
					video = 1 << 20
				}
				if mode == "overlap" && i >= 2 {
					other = 1 << 20
				}
				if i == 11 {
					video += 1 << 20
				}
				s := trialSnapshot(video, other)
				switch mode {
				case "batch":
					if i >= 5 && i < 11 {
						s.DeviceBytes += 1 << 20
					}
				case "reset":
					if i == 5 {
						s.Apps[0].Total = 0
					}
				case "reconnect":
					if i >= 5 {
						s.OnlineSince = 705
					}
				case "unpaired":
					if i == 5 {
						s.Apps = s.Apps[1:]
					}
				case "wrong ID":
					if i >= 5 {
						s.Apps[0].ID = 42
					}
				}
				original, live = nativeSample(original, scope.Measure(prev, s, original.Policy.VideoApp), base+i, live)
				prev = s
				f = measureTrial(t, f, base+i, s)
				if !reflect.DeepEqual(f.item, original) || !reflect.DeepEqual(f.live, live) {
					t.Fatal("trial changed authoritative state", i)
				}
			}
			v := f.meter.trial.view
			if mode == "steady" || mode == "overlap" {
				if v.Estimated != 7 || v.Buffered < 4 || v.Buffered > 5 || v.Estimated >= v.Charged {
					t.Fatal(v)
				}
			} else if v.Buffered != 0 || mode == "batch" && v.Batches != 1 {
				t.Fatal(v)
			}
		})
	}
}

func TestTrialBatchAndLostSample(t *testing.T) {
	f := trialFrame()
	f.item.Policy.VideoApp, f.item.Policy.VideoGapSeconds = "", 0
	plan := nativePlan{scope: usage.NewScope(f.item.Policy.Apps), reportSeconds: 10}
	view := nativeStatus{Confirmed: true}
	for i := int64(0); i <= 10; i++ {
		s := trialSnapshot(0, 0)
		s.DeviceBytes = i * 1000
		if i == 10 {
			s.Apps[0].Total = 4000
			s.Apps = append(s.Apps, usage.App{ID: 80, Name: "Other", Total: 6000})
		}
		var err error
		f, view, err = f.transition(plan, view, s, 1000+i, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i < 10 && f.meter.trial.view.Pending != i {
			t.Fatal("pending batch", i)
		}
	}
	v := f.meter.trial.view
	if v.Estimated != 4 || v.Batches != 1 || v.Charged != 4 || v.Buffered != 0 || v.Pending != 0 || v.ReportInterval != 10 {
		t.Fatal("batch treated as an instantaneous transfer", v)
	}
	after, _, err := f.transition(plan, view, usage.Snapshot{}, 1011, errors.New("missing sample"))
	if err != nil || after.meter.trial.view.Missing != 1 || after.meter.trial.view.Estimated != 4 || after.item.State.Used != 4 {
		t.Fatal("missing poll changed settled totals", after.meter.trial.view, err)
	}
}

func TestTrialAdaptiveGapReplay(t *testing.T) {
	f := trialFrame()
	var total int64
	at := int64(1000)
	f = measureTrial(t, f, at, trialSnapshot(0, 0))
	for _, gap := range []int64{1, 5, 6, 4, 50, 55, 5, 5, 6, 45, 5, 5, 50} {
		for i := int64(1); i <= gap; i++ {
			at++
			if i == gap {
				total += 1 << 20
			}
			f = measureTrial(t, f, at, trialSnapshot(total, 0))
		}
	}
	v := f.meter.trial.view
	if !v.Learned || v.Cutoff <= 6 || v.Cutoff >= 45 || v.RateSamples < 3 || v.Rate == 128<<10 {
		t.Fatal(v)
	}
	for i := 1; i <= 50; i++ {
		at++
		if i == 50 {
			total += 1 << 20
		}
		f = measureTrial(t, f, at, trialSnapshot(total, 0))
	}
	if f.meter.trial.view.Buffered != v.Buffered {
		t.Fatal("learned limit ignored")
	}
	if cutoff, ok := sessionCutoff([]int64{4, 4, 5, 5, 4, 4, 5, 5, 4, 4, 5, 5}, 120); ok || cutoff != 120 {
		t.Fatal("unimodal gaps shortened policy")
	}
	if cutoff, ok := sessionCutoff([]int64{2, 2, 2, 7, 2, 2, 2, 7, 2, 2, 2, 7}, 120); ok || cutoff != 120 {
		t.Fatal("short sub-transfers split a download window")
	}
}

func TestTrialDelayedCensoredReport(t *testing.T) {
	// Match a long-lived iKuai connection: device counters move every second,
	// while the application table reports only a small delta once per minute.
	f := trialFrame()
	f.item.Policy.VideoApp, f.item.Policy.VideoGapSeconds = "", 0
	base := int64(1000)
	var device, video int64
	for i := int64(0); i <= 120; i++ {
		if i > 0 {
			device += 1 << 20
		}
		if i > 0 && i%60 == 0 {
			video += 180 << 10
		}
		s := usage.Snapshot{Online: true, OnlineSince: 700, DeviceValid: true, DeviceBytes: device,
			Apps: []usage.App{{ID: 77, Name: "Video", Total: video}}}
		f = measureTrial(t, f, base+i, s)
	}
	v := f.meter.trial.view
	if v.Batches != 2 || v.ReportInterval != 60 || v.Estimated != 120 || v.Buffered != 0 {
		t.Fatalf("delayed application report not estimated over active seconds: %+v", v)
	}
}

func TestTrialKeepsForegroundBurstsPerSecond(t *testing.T) {
	// A six-megabyte burst every twenty seconds keeps its caching evidence;
	// it is not a censored batch merely because the counters were quiet.
	f := trialFrame()
	base := int64(1000)
	var video int64
	for i := int64(0); i <= 60; i++ {
		if i > 0 && i%20 == 0 {
			video += 6 << 20
		}
		s := trialSnapshot(video, 0)
		s.DeviceBytes = video
		f = measureTrial(t, f, base+i, s)
	}
	v := f.meter.trial.view
	if v.Batches != 0 || v.Estimated == 0 || v.Estimated >= 60 {
		t.Fatalf("foreground cache estimator was collapsed into a batch: %+v", v)
	}
}

func TestTrialDownloadCycles(t *testing.T) {
	for _, tc := range []struct {
		name string
		kib  []int64
	}{
		{"one shot", []int64{512}},
		{"two seconds", []int64{256, 256}},
		{"four seconds", []int64{128, 128, 128, 128}},
		{"slow last second", []int64{472, 40}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := measureTrial(t, trialFrame(), 1000, trialSnapshot(0, 0))
			var total int64
			for i := int64(0); i < 80; i++ {
				if i%8 < int64(len(tc.kib)) {
					total += tc.kib[i%8] << 10
				}
				f = measureTrial(t, f, 1001+i, trialSnapshot(total, 0))
			}
			v := f.meter.trial.view
			if v.Rate != (512<<10)/8 || v.RateSamples != 9 || v.Batches != 0 || v.Estimated > 72+int64(len(tc.kib)) {
				t.Fatalf("rate depends on transfer speed or unconfirmed tail: %+v", v)
			}
		})
	}
}

func TestTrialThrottledBurstBudget(t *testing.T) {
	f := measureTrial(t, trialFrame(), 1000, trialSnapshot(0, 0))
	var total int64
	for i := int64(1); i <= 4; i++ {
		total += 40 << 10
		f = measureTrial(t, f, 1000+i, trialSnapshot(total, 0))
	}
	if v := f.meter.trial.view; v.Buffer != 1 || v.Buffered != 0 {
		t.Fatalf("the first three increments were lost from the confirmed download: %+v", v)
	}
	f = measureTrial(t, f, 1005, trialSnapshot(total, 0))
	f = measureTrial(t, f, 1006, trialSnapshot(total+40<<10, 0))
	if v := f.meter.trial.view; v.Buffer != 0 || v.Buffered != 0 {
		t.Fatalf("reused a previously confirmed download: %+v", v)
	}
}

func TestTrialLowRatePlayback(t *testing.T) {
	// Sparse updates below the floor must not buy an entire idle interval.
	for _, tc := range []struct {
		kib, confirmed int64
	}{
		{256, 16},
		{128, 9},
	} {
		f := measureTrial(t, trialFrame(), 1000, trialSnapshot(0, 0))
		var total, before int64
		for i := int64(0); i <= 96; i++ {
			if i%16 == 0 {
				total += tc.kib << 10
				before = f.meter.trial.view.Estimated
			}
			f = measureTrial(t, f, 1001+i, trialSnapshot(total, 0))
		}
		if v := f.meter.trial.view; v.Rate != 16<<10 || v.Estimated-before != tc.confirmed {
			t.Fatalf("unexpected budget for %d KiB per cycle: %+v", tc.kib, v)
		}
	}
}

func TestTrialAlternatingCadence(t *testing.T) {
	// Keep the same consumption rate as the longer of two interleaved
	// cycles changes. Older cycles must not suppress the new cadence.
	const rate = 128 << 10
	f := measureTrial(t, trialFrame(), 1000, trialSnapshot(0, 0))
	at, total := int64(1001), int64(4*rate)
	f = measureTrial(t, f, at, trialSnapshot(total, 0))
	for i := range 30 {
		span, next := int64(4), int64(20)
		if i >= 14 {
			next = 32
		}
		if i%2 != 0 {
			span, next = next, span
		}
		before := f.meter.trial.view.Estimated
		for j := int64(1); j <= span; j++ {
			at++
			if j == span {
				total += next * rate
			}
			f = measureTrial(t, f, at, trialSnapshot(total, 0))
		}
		v := f.meter.trial.view
		steady := i >= 6 && i < 14 || i >= 20
		if v.Learned || steady && v.Estimated-before != span {
			t.Fatalf("cycle %d: %ds within a stream classified as a break: %+v", i, span, v)
		}
	}
}

func TestTrialHeartbeatPhaseJitter(t *testing.T) {
	for _, tc := range []struct {
		name     string
		times    []int64
		periodic int64
	}{
		{"one second jitter", []int64{1, 17, 30, 46, 62}, 2},
		{"irregular actions", []int64{1, 17, 27, 46, 62}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := measureTrial(t, trialFrame(), 1000, trialSnapshot(0, 0))
			var total int64
			for i := int64(1); i <= 62; i++ {
				if slices.Contains(tc.times, i) {
					total += 80
				}
				f = measureTrial(t, f, 1000+i, trialSnapshot(total, 0))
			}
			if v := f.meter.trial.view; v.Periodic != tc.periodic || v.Estimated != 0 {
				t.Fatalf("unexpected heartbeat classification: %+v", v)
			}
		})
	}
}
