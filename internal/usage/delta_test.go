package usage

import (
	"math"
	"testing"
)

func TestCounterEvidence(t *testing.T) {
	scope := NewScope([]string{"Media"})
	stable := App{ID: 4, Name: "Video", Level1: "Media", Total: 100}
	other := App{ID: 5, Name: "Other", Total: 100}
	before := Snapshot{Online: true, OnlineSince: 20, DeviceValid: true, DeviceBytes: 10, Apps: []App{stable, other}}
	after := before
	after.DeviceBytes += 30
	idle := scope.Measure(before, after, "Video")
	if !idle.DeviceContinuous || idle.DeviceBytes != 30 || !idle.VideoPresent || idle.AllBytes != 0 || len(idle.Matched) != 0 {
		t.Fatal("stable video baseline lost between application reports", idle)
	}
	stable.Total += 20
	newcomer := App{ID: 6, Name: "New", Level1: "Media", Total: 600}
	after.Apps = []App{other, newcomer, stable}
	updated := scope.Measure(before, after, "Video")
	if !updated.Complete || updated.AllBytes != 620 || len(updated.Matched) != 1 || updated.Matched[0].Bytes != 20 || len(updated.Hits(20)) != 1 {
		t.Fatal("an unpaired lifetime counter must only dilute the denominator", updated)
	}
	other.Total = 0
	after.Apps = []App{other, stable}
	reset := scope.Measure(before, after, "Video")
	if reset.Complete || len(reset.Matched) != 1 || reset.Matched[0].Bytes != 20 {
		t.Fatal("a reset must invalidate a batch but preserve independent direct evidence", reset)
	}
	after.Apps = []App{stable, {ID: 5, Name: "Other", Total: math.MaxInt64}, {ID: 0, Total: 200}}
	if scope.Measure(before, after, "").Complete {
		t.Fatal("overflow accepted")
	}
}
