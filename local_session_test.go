//go:build cgo

package main

import (
	"reflect"
	"testing"

	"lansteward/internal/quota"
)

func TestLocalSessionBridgesCachedPlayback(t *testing.T) {
	const client = "192.0.2.20"
	p := quota.Policy{ID: "cache", Enabled: true, Clients: []string{client}, Apps: []string{"Film"},
		Clock: quota.ClockTraffic, ThresholdBPS: 32768, DailySeconds: 300, SessionSeconds: 30, RestSeconds: 10}
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	plan := localPlan{connectionOnly: true, sessionConfig: sessionConfig{Mode: sessionEnforce, MinBytes: localMinBytes}, window: 5}
	item := allowance{Policy: p}
	var live activity
	var run localRun
	at := int64(1797000000)
	for i := int64(0); i <= 25; i++ {
		bytes := int64(0)
		if i == 1 || i == 2 || i == 18 || i == 19 {
			bytes = 200 * 1024
		}
		o := observed{valid: true, macs: map[string]string{client: "02:00:00:00:00:20"},
			payload: map[appKey]counts{{client, "Film"}: {connection: bytes}}}
		var err error
		item, live, run, err = run.sample(plan, item, o, at+i, live)
		if err != nil {
			t.Fatal(err)
		}
	}
	if item.State.Used != 20 || run.view.EstimatedSeconds != 20 || run.view.CandidateSeconds != 0 {
		t.Fatalf("cached pause was not bridged into confirmed time: %+v %+v", item.State, run.view)
	}
}

func TestLocalSessionReplay(t *testing.T) {
	const client = "192.0.2.20"
	p := quota.Policy{ID: "offline", Enabled: true, Clients: []string{client}, Apps: []string{"Film", "Radio"},
		Clock: quota.ClockTraffic, ThresholdBPS: 1024, DailySeconds: 300, SessionSeconds: 10, RestSeconds: 12}
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	compare := localPlan{connectionOnly: true, sessionConfig: sessionConfig{Mode: sessionCompare, MinBytes: localMinBytes}, window: 5}
	enforce := compare
	enforce.Mode = sessionEnforce
	control := allowance{Policy: p}
	shadow, billed := control, control
	var original, preview, live activity
	var a, b localRun
	for second := int64(0); second <= 22; second++ {
		video, radio := localMinBytes, localMinBytes
		// Sufficient volume on one app and peak on another must not combine.
		if second <= 5 {
			video, radio = 30000, 0
			if second == 1 {
				radio = 40000
			}
		}
		input := observed{valid: second != 11, macs: map[string]string{client: "02:00:00:00:00:20"},
			payload: map[appKey]counts{{client, "Film"}: {connection: video}, {client, "Radio"}: {connection: radio}}}
		now := 1797120000 + second
		control, original = samplePolicy(control, input, now, original)
		var err error
		shadow, preview, a, err = a.sample(compare, shadow, input, now, preview)
		if err != nil || !reflect.DeepEqual(control, shadow) || !reflect.DeepEqual(original, preview) {
			t.Fatalf("comparison changed original billing at %d: %v", second, err)
		}
		billed, live, b, err = b.sample(enforce, billed, input, now, live)
		if err != nil {
			t.Fatal(err)
		}
		if second == 10 || second == 17 {
			next, _, same, err := b.sample(enforce, billed, input, now, live)
			if err != nil || !reflect.DeepEqual(next, billed) || !reflect.DeepEqual(same, b) || b.view.CandidateSeconds != 5 {
				t.Fatalf("invalid first window or duplicate timestamp at %d: %v", second, err)
			}
		}
		if second < 22 && (b.view.EstimatedSeconds != 0 || billed.State.Used != 0) {
			t.Fatalf("combined apps or bridged invalid data at %d", second)
		}
	}
	if billed.State.Used != 10 || !billed.State.Pending || b.view.EstimatedSeconds != 10 || b.view.ChargedSeconds != 10 {
		t.Fatalf("concurrent applications must settle one interval: %+v", b.view)
	}
}
