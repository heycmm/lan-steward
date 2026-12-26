//go:build foreground

package main

import (
	"bytes"
	"encoding/csv"
	"os/exec"
	"strconv"
	"testing"
)

// Generate the Android lab's unlocked-foreground labels separately from
// the synthetic network traces. No Android SDK or physical device required.
func foregroundLabels(t *testing.T) map[string]map[int64]bool {
	t.Helper()
	dir := t.TempDir()
	const src = "android/foreground-lab/"
	if out, err := exec.Command("javac", "-d", dir, src+"Foreground.java", src+"Replay.java").CombinedOutput(); err != nil {
		t.Fatalf("compile foreground lab: %v, %s", err, out)
	}
	out, err := exec.Command("java", "-ea", "-cp", dir, "me.czx.ikuainexus.lab.Replay").Output()
	if err != nil {
		if status, ok := err.(*exec.ExitError); ok {
			t.Fatalf("foreground lab: %v, %s", err, status.Stderr)
		}
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(out)).ReadAll()
	if err != nil || len(rows) < 2 || len(rows[0]) != 3 {
		t.Fatalf("invalid foreground CSV: %v", err)
	}
	clips := make(map[string]map[int64]bool)
	for _, row := range rows[1:] {
		name := row[0]
		start, e1 := strconv.ParseInt(row[1], 10, 64)
		end, e2 := strconv.ParseInt(row[2], 10, 64)
		if e1 != nil || e2 != nil || start%1000 != 0 || end%1000 != 0 || start < 0 || start >= end {
			t.Fatal("invalid clip", row)
		}
		if clips[name] == nil {
			clips[name] = make(map[int64]bool)
		}
		for i := start / 1000; i < end/1000; i++ {
			clips[name][i] = true
		}
	}
	return clips
}

func labDownload(name string, second int64) int64 {
	// Both pause scenarios deliberately have exactly the same byte trace.
	switch name {
	case "continuous":
		if second%20 == 0 {
			return 6 << 20
		}
	case "mixed":
		if second%20 == 0 && (second < 100 || second >= 120 && second < 220 || second >= 260 && second < 380 || second >= 460) {
			return 6 << 20
		}
	case "paused_in_foreground", "paused_then_background":
		if second == 0 || second == 10 {
			return 6 << 20
		}
	}
	return 0
}

func TestForegroundReplay(t *testing.T) {
	clips := foregroundLabels(t)
	for _, name := range []string{"continuous", "mixed", "paused_in_foreground", "paused_then_background"} {
		t.Run(name, func(t *testing.T) {
			const origin = 1000
			end := int64(600)
			if name == "mixed" {
				end = 750
			}
			if len(clips[name]) == 0 {
				t.Fatal("missing foreground labels")
			}
			f := measureTrial(t, trialFrame(), origin, trialSnapshot(0, 0))
			official, trial := make(map[int64]bool), make(map[int64]bool)
			var video, background int64
			for i := int64(0); i < end; i++ {
				video += labDownload(name, i)
				if i%15 == 0 {
					background += 80
				}
				anchor, used := f.live.anchor, f.item.State.Used
				f = measureTrial(t, f, origin+i+1, trialSnapshot(video, background))
				// The UI history only keeps 60 seconds. Recover longer, fully
				// settled gaps from the old anchor and verify the total below.
				if f.item.State.Used > used {
					official[i] = true
				}
				if f.live.LastEstimateAt == origin+i+1 {
					for j := anchor - origin; j < i; j++ {
						official[j] = true
					}
				}
				for _, at := range f.meter.trial.confirmed {
					if at > origin {
						trial[at-origin-1] = true
					}
				}
			}
			v := f.meter.trial.view
			if int64(len(official)) != f.item.State.Used || v.Charged != f.item.State.Used || int64(len(trial)) != v.Estimated || v.Estimated <= 0 || v.Missing != 0 {
				t.Fatalf("timelines disagree with meters: %d %d %+v", len(official), len(trial), v)
			}
			for _, meter := range []struct {
				name    string
				seconds map[int64]bool
			}{{"official", official}, {"trial", trial}} {
				var missed, excess int
				for i := int64(0); i < end; i++ {
					switch {
					case clips[name][i] && !meter.seconds[i]:
						missed++
					case !clips[name][i] && meter.seconds[i]:
						excess++
					}
				}
				t.Logf("%s foreground=%d estimated=%d missed=%d excess=%d", meter.name, len(clips[name]), len(meter.seconds), missed, excess)
				// Check both errors independently. Overcharging while the
				// screen is locked cannot cancel missed foreground seconds.
				if meter.name == "trial" {
					switch name {
					case "continuous":
						if missed > 30 || excess != 0 {
							t.Error("unexpected loss of regular playback")
						}
					case "mixed":
						if missed > 40 || excess > 5 {
							t.Error("unexpected error across foreground transitions")
						}
					}
				}
			}
		})
	}
}
