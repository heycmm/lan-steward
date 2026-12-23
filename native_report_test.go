package main

import (
	"strings"
	"testing"

	"lansteward/internal/ikuai"
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

func TestNativeReportDiscardMarksGap(t *testing.T) {
	item := nativeTestAllowance()
	item.Policy.VideoApp, item.Policy.VideoGapSeconds = "", 0
	item.State = quota.State{Day: quota.Tick(item.Policy, quota.State{}, 1000).Day, LastSample: 1000}
	view := batchStatus{ReportWindowSeconds: 90}
	delta := usage.Delta{Online: true, SameSession: true, DeviceValid: true, DeviceContinuous: true, Complete: false, DeviceBytes: 100000}
	next, live, w, view := reportSample(item, delta, 1001, activity{end: 1000}, reportWindow{Seconds: 10}, view)
	if next.State.Gaps != 1 || !next.State.Gap || next.State.LastSample != 1001 || w != (reportWindow{}) {
		t.Fatalf("incomplete report was not marked as a gap: %+v window=%+v", next.State, w)
	}
	if len(live.History) != historySeconds || !strings.HasSuffix(live.History, "-") {
		t.Fatalf("discarded interval was recorded as valid activity: %q", live.History)
	}
	if view.CandidateSeconds != 0 {
		t.Fatalf("discarded intervals remained candidates: %+v", view)
	}
}

// Exercise delayed application reports against one-second device counters.
// The first interval has the same aggregate byte counts as a live observation.
func TestNativeReportCycle(t *testing.T) {
	item := nativeTestAllowance()
	item.Policy.VideoApp, item.Policy.VideoGapSeconds = "", 0
	item.Policy.ThresholdBPS = 1024
	item.Policy.SessionSeconds, item.Policy.RestSeconds = 600, 180
	item.State.Used, item.State.SessionUsed = 88, 113
	var prior ikuai.ClientSnapshot
	var live activity
	var pending reportWindow
	view := batchStatus{ReportWindowSeconds: 90}
	at := int64(1000)
	var total, video, other int64
	sample := func(delta, changed, unmatched int64) {
		t.Helper()
		total += delta
		video += changed
		other += unmatched
		next := ikuai.ClientSnapshot{Online: true, OnlineSince: 900, DeviceValid: true, DeviceBytes: total, Apps: []ikuai.ClientApp{
			{ID: 11, Name: "Video", Level1: "Media", Total: video}, {ID: 0, Name: "Unknown", Total: other},
		}}
		item, live, pending, view = reportSample(item, usage.NewScope([]string{"Video", "Media"}).Measure(prior, next, ""), at, live, pending, view)
		prior = next
		at++
	}
	sample(0, 1000000000, 500000)
	for range 58 {
		sample(700000, 0, 0)
	}
	for range 21 {
		sample(0, 0, 0)
	}
	if item.State.Used != 88 || view.CandidateSeconds != 58 {
		t.Fatal("unconfirmed traffic charged or idle time included")
	}
	sample(0, 47337702, 3517177)
	if view.LastBatchSeconds != 54 || item.State.SessionUsed != 167 || item.State.Used != 142 || item.State.EstimatedToday != 54 {
		t.Fatal(item.State, view)
	}
	for range 60 {
		sample(50000, 0, 0)
	}
	sample(0, 0, 3000000)
	sample(0, 20000000, 0)
	if item.State.Used != 142 || view.CandidateSeconds != 0 {
		t.Fatal("unrelated or idle traffic charged")
	}
	for range 30 {
		sample(100000, 0, 0)
	}
	at += 2
	sample(100000, 3100000, 0)
	if item.State.Used != 142 || view.CandidateSeconds != 0 {
		t.Fatal("bridged sampler gap")
	}
	for range 10 {
		sample(100000, 0, 0)
	}
	total = 0
	sample(0, 1000000, 0)
	if item.State.Used != 142 || view.CandidateSeconds != 0 {
		t.Fatal("bridged reset")
	}
	for range 8 {
		for range 59 {
			sample(100000, 0, 0)
		}
		sample(100000, 6000000, 0)
	}
	if !item.State.Pending || item.State.RestUntil != 0 || item.State.SessionUsed != 600 || item.State.Used != 575 || view.LastBatchSeconds != 13 {
		t.Fatal(item.State, view)
	}
	ack := quota.Confirm(item.Policy, item.State, at)
	if ack.RestUntil != at+180 || ack.Pending {
		t.Fatal("unconfirmed break")
	}
	resumed := quota.Tick(item.Policy, ack, at+180)
	if resumed.SessionUsed != 0 || resumed.Used != 575 || resumed.RestUntil != 0 {
		t.Fatal("daily balance not retained")
	}
}

func TestNativeReportDelayedCensoredReport(t *testing.T) {
	item := nativeTestAllowance()
	item.Policy.VideoApp, item.Policy.VideoGapSeconds = "", 0
	item.Policy.ThresholdBPS = 1024
	item.Policy.SessionSeconds, item.Policy.RestSeconds = 600, 180
	var prior ikuai.ClientSnapshot
	var live activity
	var pending reportWindow
	view := batchStatus{ReportWindowSeconds: 90}
	at := int64(1000)
	var device, video int64
	step := func(deviceDelta, appDelta int64) {
		t.Helper()
		device += deviceDelta
		video += appDelta
		next := ikuai.ClientSnapshot{Online: true, OnlineSince: 900, DeviceValid: true, DeviceBytes: device,
			Apps: []ikuai.ClientApp{{ID: 11, Name: "Video", Total: video}}}
		item, live, pending, view = reportSample(item, usage.NewScope([]string{"Video"}).Measure(prior, next, ""), at, live, pending, view)
		prior = next
		at++
	}
	step(0, 0)
	for i := 1; i <= 59; i++ {
		step(1<<20, 0)
	}
	step(1<<20, 180<<10)
	if item.State.Used != 60 || item.State.SessionUsed != 60 || view.LastBatchSeconds != 60 || view.CandidateSeconds != 0 {
		t.Fatalf("censored application report was not settled over active seconds: %+v %+v", item.State, view)
	}
}
