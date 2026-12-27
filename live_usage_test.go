package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

func TestTrafficWindowPreservesGapsAndIdle(t *testing.T) {
	start := int64(1797120000)
	s := usage.Snapshot{Online: true, OnlineSince: start - 100, DeviceValid: true, DownloadBytes: 400, UploadBytes: 100}
	h := (deviceHistory{}).observe(s, start)
	s.DownloadBytes += 90
	s.UploadBytes += 3
	h = h.observe(s, start+1)
	first := h.rates
	h = h.observe(s, start+2)
	s.UploadBytes += 999
	h = h.observe(s, start+4)
	s.DownloadBytes-- // A one-direction reset can be hidden by a growing total.
	s.UploadBytes += 500
	h = h.observe(s, start+5)
	s.DownloadBytes += 20
	h = h.observe(s, start+6)
	if !reflect.DeepEqual(h.rates.Samples[54:], [][]int64{{90, 3}, {0, 0}, nil, nil, nil, {20, 0}}) ||
		!reflect.DeepEqual(first.Samples[59], []int64{90, 3}) {
		t.Fatalf("timeline or earlier response changed: %v", h.rates.Samples[54:])
	}
	if h.observe(s, start+6).rates != h.rates || h.observe(usage.Snapshot{}, start+7).rates != nil {
		t.Fatal("duplicate or disconnected device kept an invalid baseline")
	}
	s.OnlineSince++
	h = h.observe(s, start+7)
	if !reflect.DeepEqual(h.rates.Samples, [historySeconds][]int64{}) {
		t.Fatal("traffic crossed device sessions")
	}
	for i := int64(8); i <= 70; i++ {
		s.DownloadBytes += i
		h = h.observe(s, start+i)
	}
	if h.rates.Samples[0][0] != 11 || h.rates.Samples[59][0] != 70 {
		t.Fatal("expected only the last minute")
	}
}

func TestProjectionDoesNotSpendTheAllowance(t *testing.T) {
	const at int64 = 1797120000
	a := nativeTestAllowance()
	a.State = quota.Tick(a.Policy, quota.State{Used: 150, SessionUsed: 298, LastSample: at, LastCharged: at}, at)
	n := &nativeStatus{Ready: true, Confirmed: true, Online: true, LastSample: at, Session: &sessionView{sessionConfig: sessionConfig{Mode: sessionEnforce}}}
	v := usageView{Native: n, Policy: a.Policy, State: a.State}
	p := v.displayClock(at, at)
	if p == nil || p.From != at || p.Until != at+2 || v.State != a.State {
		t.Fatal("would exceed the remaining segment or modify the actual quota")
	}
	v.State.SessionUsed = 40
	v.State.Used = 3599
	if clock := v.displayClock(at, at); clock == nil || clock.Until != at+1 {
		t.Fatal("daily cap ignored")
	}
	v.State.Used = 150
	v.TimePlan = &timePlanView{Boundary: at + 3}
	if clock := v.displayClock(at, at); clock == nil || clock.Until != at+3 {
		t.Fatal("schedule boundary ignored")
	}
	v.Projection = v.displayClock(at, at)
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var decoded usageView
	if err = json.Unmarshal(raw, &decoded); err != nil || decoded.State.Used != 150 || decoded.Projection == nil || decoded.Projection.From != at {
		t.Fatalf("read-only usage view lost the settlement or projection: %v", err)
	}
	if v.displayClock(at, 0) != nil || v.displayClock(at+4, at) != nil || v.displayClock(at, at-100) != nil {
		t.Fatal("unconfirmed, stale or interrupted session still ticking")
	}
	n.Online = false
	if v.displayClock(at, at) != nil {
		t.Fatal("offline clock")
	}
	n.Online = true
	v.Reason = "rest"
	if v.displayClock(at, at) != nil {
		t.Fatal("resting clock")
	}
}
