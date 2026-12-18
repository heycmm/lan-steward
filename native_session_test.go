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
				if test.meter.run.history != nil || test.meter.run.view.CandidateSeconds != 0 || test.meter.run.view.EstimatedSeconds != 120 {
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
	for _, pause := range []int64{60, 120} {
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
		if r.view.Reports != 2 || pause == 60 && r.view.EstimatedSeconds != 180 || pause == 120 && r.view.EstimatedSeconds != 0 {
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
