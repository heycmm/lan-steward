//go:build cgo

package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"lansteward/internal/ikuai"
	"lansteward/internal/usage"
)

func TestNativeSessionAccounting(t *testing.T) {
	for _, stream := range []string{"batch", "playback"} {
		for _, mode := range []string{sessionCompare, sessionEnforce} {
			t.Run(stream+"/"+mode, func(t *testing.T) {
				item := nativeTestAllowance()
				item.Policy.Clients = item.Policy.Clients[:1]
				item.Policy.SessionSeconds = 600
				item.Policy.ThresholdBPS = 1024
				item.State.Used, item.State.SessionUsed = 480, 505
				actual := nativeTimer{scope: usage.NewScope([]string{"Video"})}
				if stream == "batch" {
					item.Policy.VideoApp, item.Policy.VideoGapSeconds = "", 0
					actual.ReportWindowSeconds = 90

				}
				test := nativeTimer{scope: actual.scope}
				test.ReportWindowSeconds = actual.ReportWindowSeconds

				test.Session = &sessionConfig{Mode: mode, MinBytes: 131072}
				original := item
				var baseline, live activity
				var device, app int64
				for i := int64(0); i <= 120; i++ {
					if i > 0 && i%20 == 1 {
						device += 5000000
					}
					if i%60 == 0 {
						app = device
					}
					snapshot := ikuai.ClientSnapshot{Online: true, OnlineSince: 90, DeviceValid: true, DeviceBytes: device, Apps: []ikuai.ClientApp{{ID: 7, Name: "Video", Total: app}}}
					at := int64(1797120000) + i
					original, baseline = readSample(t, &actual, original, snapshot, at, baseline)
					item, live = readSample(t, &test, item, snapshot, at, live)
					if mode == sessionCompare && (!reflect.DeepEqual(item, original) || !reflect.DeepEqual(live, baseline)) {
						t.Fatalf("comparison changed the original meter at second %d", i)
					}
					if i == 60 {
						before := nativeFrame{item: item, live: live, meter: test.meter}
						duplicate, err := before.measure(test.plan(), ikuai.ClientSnapshot{}, at)
						if err != nil || !reflect.DeepEqual(before, duplicate) {
							t.Fatal("duplicate second changed candidate or baseline")
						}
					}
					if i == 60 && (test.meter.run.view.CandidateSeconds != 60 || test.meter.run.view.EstimatedSeconds != 0) {
						t.Fatal("charged unconfirmed evidence")
					}
					if mode == sessionEnforce && i >= 60 && i < 120 {
						n := test.status(at)
						n.Online, n.Confirmed, n.Ready, n.LastSample = true, true, true, at
						row := usageView{Policy: item.Policy, State: item.State, Native: &n}
						clock := row.displayClock(at, test.meter.run.projectFrom)
						if clock == nil || clock.From != 1797120060 || clock.Until <= at || row.State.Used != 480 {
							t.Fatalf("second %d: view did not advance independently of the settled counter", i)
						}
					}
				}
				v := test.status(1797120120).Session
				if v.Reports != 2 || v.EstimatedSeconds != 120 || v.ChargedSeconds != item.State.Used-480 {
					t.Fatal(v, item.State)
				}
				if mode == sessionEnforce && (!item.State.Pending || item.State.Used != 575 || item.State.EstimatedSession != 95 || item.State.SessionUsed != 600) {
					t.Fatal("incorrect budget clamp or double charge", item.State)
				}
				if mode == sessionCompare && stream == "batch" && v.ChargedSeconds != 6 {
					t.Fatal("unexpected legacy batch settlement", v)
				}
				if mode == sessionCompare && item.State.Pending {
					t.Fatal("comparison alone requested a break")
				}
				raw, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				var values map[string]any
				if json.Unmarshal(raw, &values) != nil || values["mode"] != mode || values["min_bytes"] != float64(131072) {
					t.Fatal("missing session view")
				}
				test.meter.run = test.meter.run.interrupted("offline")
				if test.meter.run.history != nil || test.meter.run.projectFrom != 0 || test.meter.run.view.CandidateSeconds != 0 || test.meter.run.view.EstimatedSeconds != 120 {
					t.Fatal("offline history")
				}
			})
		}
	}
}

func TestSessionContinuity(t *testing.T) {
	const epoch int64 = 1797120000
	for _, cause := range []string{"reconnect", "counter", "gap", "midnight", "identity", "slow", "different", "missing"} {
		t.Run(cause, func(t *testing.T) {
			var prior ikuai.ClientSnapshot
			var run sessionRun
			for i := int64(0); i <= 120; i++ {
				at := epoch + i
				if cause == "midnight" {
					at = 57600 + i - 90
				}
				stamp := int64(500)
				appID := int64(7)
				size := int64(100000)
				if cause == "slow" {
					size = 18000
				}
				bytes := i * size
				valid := true
				if i >= 90 {
					switch cause {
					case "reconnect":
						stamp++
					case "counter":
						bytes -= 90 * size
					case "gap":
						at++
					case "identity":
						appID++
					case "missing":
						valid = false
					}
				}
				one, two := int64(0), int64(0)
				if i >= 60 {
					one = 1000000
				}
				if i == 120 {
					if cause == "different" {
						two = 1000000
					} else {
						one += 1000000
					}
				}
				snap := ikuai.ClientSnapshot{Online: true, OnlineSince: stamp, DeviceValid: valid, DeviceBytes: bytes, Apps: []ikuai.ClientApp{{ID: appID, Name: "Video", Total: one}, {ID: 9, Name: "Other", Total: two}}}
				last := at - 1
				if cause == "gap" && i == 90 {
					last--
				}
				run = run.start(sessionConfig{Mode: sessionCompare, MinBytes: 131072}, at)
				next, amount, err := run.observe(usage.NewScope([]string{"Video", "Other"}).Measure(prior, snap, ""), at, last, 1024)
				if err != nil || amount != 0 {
					t.Fatal("unexpected credit", amount, err)
				}
				run, prior = next, snap
			}
		})
	}
}

func TestSessionConfirmedSilence(t *testing.T) {
	for _, pause := range []int64{0, 19, 59, 60, 120} {
		var r sessionRun
		var prior ikuai.ClientSnapshot
		var bytes int64
		for i := int64(0); i <= 120+pause; i++ {
			if i > 0 && (i <= 60 || i > 60+pause) {
				bytes += 100000
			}
			current := ikuai.ClientSnapshot{Online: true, OnlineSince: 500, DeviceValid: true, DeviceBytes: bytes, Apps: []ikuai.ClientApp{{ID: 7, Name: "Video", Total: bytes / 6000000 * 6000000}}}
			at := int64(1000) + i
			var err error
			r = r.start(sessionConfig{Mode: sessionCompare, MinBytes: 131072}, at)
			r, _, err = r.observe(usage.NewScope([]string{"Video"}).Measure(prior, current, ""), at, at-1, 1024)
			if err != nil || (i < 120+pause && r.view.EstimatedSeconds != 0) {
				t.Fatal("premature credit", i, err)
			}
			prior = current
		}
		if r.view.Reports != 2 || pause <= 60 && r.view.EstimatedSeconds != 120+pause || pause == 120 && r.view.EstimatedSeconds != 0 {
			t.Fatal("wrong quiet interval accounting", pause, r.view)
		}
	}
}

func readSample(t *testing.T, n *nativeTimer, item allowance, sample usage.Snapshot, at int64, prev activity) (allowance, activity) {
	t.Helper()
	f, err := (nativeFrame{item: item, live: prev, meter: n.meter}).measure(n.plan(), sample, at)
	if err != nil {
		t.Fatal(err)
	}
	n.meter = f.meter
	return f.item, f.live
}

func sessionDelta(device, matched int64) usage.Delta {
	d := usage.Delta{Online: true, SameSession: true, DeviceValid: true, DeviceContinuous: true, Complete: true, DeviceBytes: device}
	if matched > 0 {
		d.AllBytes = matched
		d.Matched = []usage.Change{{ID: 7, Name: "Video", Bytes: matched, PreviouslyMatched: true}}
	}
	return d
}

func TestNativeSessionPreHitIdleIsNotCharged(t *testing.T) {
	for _, idle := range []int64{10, 60, 89} {
		run := sessionRun{}
		at := int64(1000)
		for i := int64(0); i < idle; i++ {
			run = run.start(sessionConfig{Mode: sessionCompare, MinBytes: 131072}, at)
			var err error
			run, _, err = run.observe(sessionDelta(0, 0), at, at-1, 1024)
			if err != nil {
				t.Fatal(err)
			}
			at++
		}
		for i := 0; i < 2; i++ {
			run = run.start(sessionConfig{Mode: sessionCompare, MinBytes: 131072}, at)
			var err error
			run, _, err = run.observe(sessionDelta(200000, 200000), at, at-1, 1024)
			if err != nil {
				t.Fatal(err)
			}
			at++
		}
		if run.view.EstimatedSeconds != 2 {
			t.Fatalf("idle %ds charged as active time: %+v", idle, run.view)
		}
	}
}

func TestNativeSessionQuietSegmentsSilence(t *testing.T) {
	start := func(run sessionRun, at int64, d usage.Delta) sessionRun {
		t.Helper()
		run = run.start(sessionConfig{Mode: sessionCompare, MinBytes: 131072}, at)
		next, _, err := run.observe(d, at, at-1, 1024)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	// Build an active first interval of 60 one-second observations where the
	// app report arrives only at the end, then pause 70 seconds.
	run := sessionRun{}
	at := int64(1000)
	for i := 0; i < 59; i++ {
		run = start(run, at, sessionDelta(100000, 0))
		at++
	}
	run = start(run, at, sessionDelta(100000, 200000))
	at++
	for i := 0; i < 70; i++ {
		run = start(run, at, sessionDelta(0, 0))
		at++
	}
	run = start(run, at, sessionDelta(100000, 200000))
	if run.view.EstimatedSeconds != 121 {
		t.Fatalf("70s pause was not split into one bridged minute: %+v", run.view)
	}

	// Two full silent minutes cannot bridge.
	run = sessionRun{}
	at = 2000
	for i := 0; i < 59; i++ {
		run = start(run, at, sessionDelta(100000, 0))
		at++
	}
	run = start(run, at, sessionDelta(100000, 200000))
	at++
	for i := 0; i < 120; i++ {
		run = start(run, at, sessionDelta(0, 0))
		at++
	}
	run = start(run, at, sessionDelta(100000, 200000))
	if run.view.EstimatedSeconds != 0 {
		t.Fatalf("two silent minutes bridged: %+v", run.view)
	}

	// Some unrelated background traffic before a silent minute must not hide
	// that minute or charge the background second as active time.
	run = sessionRun{}
	at = 3000
	run = start(run, at, sessionDelta(10000, 0))
	at++
	for i := 0; i < 60; i++ {
		run = start(run, at, sessionDelta(0, 0))
		at++
	}
	for i := 0; i < 2; i++ {
		run = start(run, at, sessionDelta(200000, 200000))
		at++
	}
	if run.view.EstimatedSeconds != 2 {
		t.Fatalf("background traffic prevented quiet segmentation: %+v", run.view)
	}
}

func TestNativeSessionCensoredReports(t *testing.T) {
	for _, mode := range []string{sessionCompare, sessionEnforce} {
		t.Run(mode, func(t *testing.T) {
			item := nativeTestAllowance()
			item.Policy.Clients = item.Policy.Clients[:1]
			item.Policy.VideoApp, item.Policy.VideoGapSeconds = "", 0
			item.Policy.SessionSeconds, item.Policy.RestSeconds = 600, 180
			item.Policy.ThresholdBPS = 1024
			n := nativeTimer{scope: usage.NewScope([]string{"Video"})}
			n.Session = &sessionConfig{Mode: mode, MinBytes: 131072}
			var device, app int64
			var live activity
			for i := int64(0); i <= 120; i++ {
				if i > 0 {
					device += 1 << 20
				}
				if i > 0 && i%60 == 0 {
					app += 180 << 10
				}
				snapshot := ikuai.ClientSnapshot{Online: true, OnlineSince: 900, DeviceValid: true, DeviceBytes: device,
					Apps: []ikuai.ClientApp{{ID: 7, Name: "Video", Total: app}}}
				item, live = readSample(t, &n, item, snapshot, 1797120000+i, live)
			}
			v := n.status(1797120120).Session
			if v.Reports != 2 || v.EstimatedSeconds != 120 {
				t.Fatalf("unexpected session estimate: %+v", v)
			}
			if mode == sessionEnforce && (item.State.Used != 120 || v.ChargedSeconds != 120 || item.State.SessionUsed != 120) {
				t.Fatalf("enforce did not settle censored reports: %+v %+v", item.State, v)
			}
			if mode == sessionCompare && item.State.Used != 2 {
				t.Fatalf("compare altered the legacy meter: %+v", item.State)
			}
		})
	}
}

func TestNativeReportsWithUnrelatedUpdates(t *testing.T) {
	// The video counter advances every minute while an unrelated application
	// reports small transfers. Only the video is selected.
	for _, tc := range []struct {
		name            string
		mode            string
		window, charged int64
	}{
		{"direct", sessionCompare, 0, 2},
		{"batch", sessionCompare, 90, 118},
		{"session", sessionEnforce, 90, 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := trialFrame()
			f.item.Policy.VideoApp, f.item.Policy.VideoGapSeconds = "", 0
			f.item.Policy.ThresholdBPS = 1024
			plan := nativePlan{scope: usage.NewScope([]string{"Video"}), reportSeconds: tc.window,
				session: &sessionConfig{Mode: tc.mode, MinBytes: 128 << 10}}
			var video, other int64
			for i := int64(0); i <= 120; i++ {
				if i > 0 && i%60 == 0 {
					video += 180 << 10
				} else if i%15 == 0 && i > 0 {
					other += 1024
				}
				s := trialSnapshot(video, other)
				s.DeviceBytes = i << 20
				var err error
				f, err = f.measure(plan, s, 1000+i)
				if err != nil {
					t.Fatal(err)
				}
				if i < 60 && (f.item.State.Used != 0 || f.meter.trial.view.Estimated != 0) {
					t.Fatal("unrelated traffic earned time", i)
				}
			}
			r, v := f.meter.run.view, f.meter.trial.view
			// Each batch includes 3 KiB of unrelated traffic in its denominator.
			if r.Reports != 2 || r.EstimatedSeconds != 120 || v.Estimated != 118 || v.Batches != 2 ||
				v.ReportInterval != 60 || v.Charged != tc.charged || f.item.State.Used != tc.charged {
				t.Fatalf("fragmented application reports: session=%+v trial=%+v used=%d", r, v, f.item.State.Used)
			}
		})
	}
}

func TestNativeSessionBetweenDownloads(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		pause, secondID, want int64
	}{
		{"short cache", 19, 77, 21},
		{"just under a minute", 59, 77, 61},
		{"whole minute", 60, 77, 62},
		{"different app", 19, 78, 0},
		{"two quiet intervals", 120, 77, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := trialFrame()
			f.item.Policy.VideoApp, f.item.Policy.VideoGapSeconds = "", 0
			plan := nativePlan{scope: usage.NewScope(f.item.Policy.Apps),
				session: &sessionConfig{Mode: sessionEnforce, MinBytes: 128 << 10}}
			var video, other int64
			for i := int64(0); i <= tc.pause+2; i++ {
				if i == 1 || i == tc.pause+2 && tc.secondID == 77 {
					video += 6 << 20
				} else if i == tc.pause+2 {
					other += 6 << 20
				}
				var err error
				f, err = f.measure(plan, trialSnapshot(video, other), 1000+i)
				if err != nil {
					t.Fatal(err)
				}
				if i < tc.pause+2 && f.item.State.Used != 0 {
					t.Fatal("charged before the second download", i)
				}
			}
			if v := f.meter.run.view; v.EstimatedSeconds != tc.want || f.item.State.Used != tc.want {
				t.Fatalf("want %ds, got %+v", tc.want, v)
			}
		})
	}
}

func TestNativeSessionWeakReportAfterPause(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		pause, window, id, want int64
	}{
		{"one weak update", 4, 1, 77, 3},
		{"delayed weak update", 4, 5, 77, 7},
		{"under one minute", 54, 5, 77, 7},
		{"full unconfirmed minute", 55, 5, 77, 0},
		{"different download", 4, 5, 78, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := trialFrame()
			plan := nativePlan{scope: usage.NewScope(f.item.Policy.Apps),
				session: &sessionConfig{Mode: sessionEnforce, MinBytes: 128 << 10}}
			last := 2 + tc.pause + tc.window
			var video, other, device int64
			for i := int64(0); i <= last; i++ {
				switch {
				case i == 1 || i == last && tc.id == 77:
					video += 1 << 20
					device += 1 << 20
				case i == last:
					other += 1 << 20
					device += 1 << 20
				case i > 1+tc.pause:
					device += 1024
					if i == last-1 {
						video += tc.window * 1024
					}
				}
				snapshot := trialSnapshot(video, other)
				snapshot.DeviceBytes = device
				var err error
				f, err = f.measure(plan, snapshot, 1000+i)
				if err != nil {
					t.Fatal(err)
				}
				if i < last && f.item.State.Used != 0 {
					t.Fatal("weak report confirmed usage", i)
				}
			}
			v := f.meter.run.view
			if v.Reports != 3 || v.EstimatedSeconds != tc.want || f.item.State.Used != tc.want {
				t.Fatalf("want %ds without the leading pause, got %+v, used %d", tc.want, v, f.item.State.Used)
			}
		})
	}
}

func TestNativeRewardsRequireMatchingConfirmedApplication(t *testing.T) {
	item := nativeTestAllowance()
	item.Policy.Clients = item.Policy.Clients[:1]
	item.Policy.Plan = rewardPlan()
	n := nativeTimer{scope: usage.NewScope([]string{"Video", "Other"})}
	n.Session = &sessionConfig{Mode: sessionEnforce, MinBytes: 131072}
	var live activity
	start := int64(1797120000)
	var device, video, other int64
	for i := int64(0); i <= 7; i++ {
		if i > 0 {
			other += 200000
			device += 200000
		}
		if i >= 2 {
			video += 200000
			device += 200000
		}
		snapshot := usage.Snapshot{Online: true, OnlineSince: 90, DeviceValid: true, DeviceBytes: device, Apps: []usage.App{{ID: 7, Name: "Video", Total: video}, {ID: 8, Name: "Other", Total: other}}}
		item, live = readSample(t, &n, item, snapshot, start+i, live)
		if i == 2 && (item.State.Used != 2 || item.State.Rewards != nil) {
			t.Fatal("another app's confirmed time credited an unconfirmed first hit")
		}
		if i == 3 && (item.State.Rewards == nil || len(item.State.Rewards.Entries) != 0 || item.State.Rewards.Progress[0].Seconds != 1) {
			t.Fatal("shared time counted twice", item.State)
		}
	}
	if item.State.Rewards == nil || len(item.State.Rewards.Entries) != 1 || item.State.Rewards.Entries[0].At != start+4 || item.State.Used != 7 {
		t.Fatal("incorrect confirmed reward", item.State)
	}
}

func TestNativeRewardFinishesTheConfirmedBatch(t *testing.T) {
	f := trialFrame()
	f.item.Policy.Plan = rewardPlan()
	p := &f.item.Policy
	p.Plan.Rules[0].App = "Video"
	p.Plan.Rules[0].Threshold = 1
	p.SessionSeconds = 1
	p.DailySeconds = 1
	p.RestSeconds = 8
	plan := nativePlan{scope: usage.NewScope([]string{"Video"}), session: &sessionConfig{Mode: sessionEnforce, MinBytes: 1024}}
	for i := int64(0); i <= 2; i++ {
		cur := usage.Snapshot{Online: true, OnlineSince: 100, DeviceValid: true, DeviceBytes: i * 200000, Apps: []usage.App{{Name: "Video", ID: 7, Total: i * 200000}}}
		var err error
		f, err = f.measure(plan, cur, 1000+i)
		if err != nil {
			t.Fatal(err)
		}
	}
	s := f.item.State
	if s.Used != 2 || s.EstimatedToday != 2 || s.SessionUsed != 2 || s.Pending || s.Rewards == nil || len(s.Rewards.Entries) != 1 || f.meter.run.view.ChargedSeconds != 2 {
		t.Fatalf("confirmed time clipped after a last-second credit: %+v", s)
	}
}
