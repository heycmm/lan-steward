package quota

import (
	"encoding/json"
	"testing"
	"time"
)

func testPolicy() Policy {
	return Policy{ID: "video", Clients: []string{"192.0.2.5", "192.0.2.6"}, Apps: []string{"Video", "Movie"},
		DailySeconds: 90, SessionSeconds: 30, RestSeconds: 20, Clock: ClockElapsed, ThresholdBPS: 100, Enabled: true}
}

func TestElapsedWindowSurvivesIdleAndRestart(t *testing.T) {
	p := testPolicy()
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	s := Sample(p, State{}, 1008, 0, true)
	s = Sample(p, s, 1009, 99, true)
	if s.Deadline != 0 || s.Used != 0 {
		t.Fatal("low traffic started the session")
	}
	s = Sample(p, s, 1010, 100, true)
	s = Sample(p, s, 1011, 0, true)
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var restored State
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	s = Restart(p, restored, 1027)
	if s.Deadline != 1040 || s.SessionUsed != 17 || s.Used != 1 || s.LastSample != 0 || s.Gaps != 1 {
		t.Fatalf("lost or overcharged elapsed window: %+v", s)
	}
	s = Sample(p, s, 1040, 0, false)
	if !s.Pending || s.RestUntil != 0 || Reason(p, s, 1045) != "rest" {
		t.Fatalf("unconfirmed break expired: %+v", s)
	}
	s = Confirm(p, s, 1050)
	s = Confirm(p, s, 1060)
	if s.RestUntil != 1070 || s.Pending {
		t.Fatalf("break was shortened or extended: %+v", s)
	}
	s = Tick(p, s, 1070)
	if s.Used != 1 || s.SessionUsed != 0 || Reason(p, s, 1070) != "" {
		t.Fatalf("invalid release: %+v", s)
	}
}

func TestTrafficSamplingSkipsGaps(t *testing.T) {
	p := testPolicy()
	p.DailySeconds, p.SessionSeconds, p.ThresholdBPS, p.Clock = 0, 2, 0, ClockTraffic
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	s := Sample(p, State{}, 1000, 800, true)
	s = Sample(p, s, 1001, 0, true)
	s = Sample(p, s, 1002, 500, true)
	s = Sample(p, s, 1002, 500, true)
	s = Sample(p, s, 1003, 500, false)
	s = Sample(p, s, 1004, 500, false)
	s = Sample(p, s, 1005, 500, true)
	s = Sample(p, s, 1010, 500, true)
	s = Sample(p, s, 1009, 500, true)
	if s.Gaps != 3 || s.SessionUsed != 1 || s.Deadline != 0 || s.Pending {
		t.Fatalf("gap or duplicate sample was charged: %+v", s)
	}
	s = Sample(p, s, 1010, 1, true)
	if !s.Pending || Reason(p, s, 1010) != "rest" {
		t.Fatal("active intervals did not accumulate")
	}
}

func TestDailyAndRestCrossBeijingMidnight(t *testing.T) {
	p := testPolicy()
	p.DailySeconds, p.SessionSeconds, p.Clock = 2, 2, ClockTraffic
	midnight := time.Date(2026, 5, 4, 16, 0, 0, 0, time.UTC).Unix()
	s := Sample(p, State{}, midnight-7, 0, true)
	s = Sample(p, s, midnight-6, 500, true)
	s = Sample(p, s, midnight-5, 500, true)
	s = Confirm(p, s, midnight-5)
	if Reason(p, s, midnight-5) != "daily" || s.RestUntil != midnight {
		t.Fatal("daily cap and break must expire together")
	}
	s = Tick(p, s, midnight)
	if s.Used != 0 || s.SessionUsed != 0 || s.RestUntil != 0 || Reason(p, s, midnight) != "" {
		t.Fatalf("cross-day break retained: %+v", s)
	}

	p.SessionSeconds, p.RestSeconds, p.Clock = 0, 0, ""
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	s = Sample(p, State{}, midnight-7, 0, true)
	s = Sample(p, s, midnight-6, 500, true)
	s = Sample(p, s, midnight-5, 500, true)
	if Reason(p, s, midnight-1) != "daily" || Reason(p, s, midnight) != "" {
		t.Fatal("daily limit did not expire at Beijing midnight")
	}
}

func TestMidnightClearsSessionEvenWithoutDailyExhaustion(t *testing.T) {
	p := testPolicy()
	midnight := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC).Unix()
	for _, prior := range []State{
		{SessionUsed: 8, Deadline: midnight + 15, ElapsedActive: 4},
		{SessionUsed: 8, Frozen: true},
		{SessionUsed: 8, EstimatedSession: 3, EstimatedToday: 3},
		{SessionUsed: p.SessionSeconds, Pending: true},
		{SessionUsed: p.SessionSeconds, RestUntil: midnight + 50},
	} {
		prior.Day, prior.LastSample, prior.LastCharged = date(midnight-1), midnight-1, midnight-2
		prior.Used, prior.Gaps = 10, 3
		want := State{Day: "2027-01-01", Gaps: 3}
		if got := Tick(p, prior, midnight); got != want || Confirm(p, prior, midnight+1) != want {
			t.Fatalf("new day inherited session: %+v from %+v", got, prior)
		}
		if got := SampleInterval(p, prior, midnight+1, 3, 9000, true); got.Deadline != 0 || got.Used != 0 || got.LastSample != midnight+1 {
			t.Fatalf("cross-day delta started a new session: %+v", got)
		}
	}
}

func TestDisableFreezesAndRestIsIdempotent(t *testing.T) {
	p := testPolicy()
	s := Sample(p, State{}, 1000, 500, true)
	off := p
	off.Enabled = false
	s = Reconfigure(p, off, s, 1010)
	s = Reconfigure(off, p, s, 1110)
	if s.SessionUsed != 10 || s.Deadline != 1130 {
		t.Fatalf("pause changed remaining time: %+v", s)
	}
	s = Confirm(p, Rest(p, s, 1115), 1116)
	s = Rest(p, s, 1117)
	if s.RestUntil != 1136 || s.Pending {
		t.Fatalf("manual rest was extended: %+v", s)
	}
}

func TestResumeBindsToCurrentBreakAndKeepsDailyCap(t *testing.T) {
	p := testPolicy()
	s := State{Day: date(1000), RestUntil: 1100, Used: p.DailySeconds, SessionUsed: 30, Gaps: 3}
	if got, err := EndRest(p, s, 1099, 1000); err == nil || got != s {
		t.Fatal("stale confirmation changed a newer break")
	}
	next, err := EndRest(p, s, 1100, 1000)
	if err != nil || next.Used != s.Used || next.Gaps != 3 || next.RestUntil != 0 || Reason(p, next, 1000) != "daily" {
		t.Fatal("daily cap bypassed or accounting changed")
	}
	if _, err := EndRest(p, next, 1100, 1001); err == nil {
		t.Fatal("replayed confirmation was accepted")
	}
}

func TestClockSwitchCarriesOnlyMeasuredTime(t *testing.T) {
	fixed := testPolicy()
	active := fixed
	active.Clock = ClockTraffic
	s := Sample(fixed, State{Used: 17}, 1000, 0, true)
	s = Sample(fixed, s, 1001, 900, true)
	s = Sample(fixed, s, 1002, 80, true)
	s = Sample(fixed, s, 1003, 0, true)
	s = Reconfigure(fixed, active, s, 1025)
	if s.LastCharged != 1001 || s.Deadline != 0 || s.SessionUsed != 1 || s.Used != 18 {
		t.Fatalf("incorrect clock migration: %+v", s)
	}
	s = Sample(active, s, 1026, 0, true)
	s = Sample(active, s, 1027, 900, true)
	s = Reconfigure(active, fixed, s, 1027)
	s = Reconfigure(fixed, active, s, 1035)
	if s.LastCharged != 1027 || s.Deadline != 0 || s.SessionUsed != 2 || s.Used != 19 {
		t.Fatalf("switch lost activity: %+v", s)
	}
}

func TestDuplicateInvalidSampleDoesNotGap(t *testing.T) {
	p := testPolicy()
	p.Clock = ClockTraffic
	p.DailySeconds, p.SessionSeconds, p.RestSeconds = 30, 0, 0
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	s := Sample(p, State{}, 1000, 500, true)
	s = Sample(p, s, 1001, 500, true)
	if s.Used != 1 || s.Gaps != 0 {
		t.Fatalf("baseline or first sample failed: %+v", s)
	}
	s = Sample(p, s, 1001, 500, false)
	if s.Used != 1 || s.Gaps != 0 || s.Gap || s.LastSample != 1001 {
		t.Fatalf("same-second invalid sample reset the baseline: %+v", s)
	}
	s = Sample(p, s, 1002, 500, true)
	if s.Used != 2 || s.Gaps != 0 || s.Gap {
		t.Fatalf("valid second after duplicate was lost: %+v", s)
	}
}

func TestSampleIntervalChargesWholeLateWindow(t *testing.T) {
	p := testPolicy()
	p.Clock = ClockTraffic
	p.DailySeconds, p.SessionSeconds, p.RestSeconds, p.ThresholdBPS = 30, 0, 0, 100
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	s := Sample(p, State{}, 1000, 0, true)
	s = SampleInterval(p, s, 1002, 2, 400, true)
	if s.Used != 2 || s.Gaps != 0 || s.LastSample != 1002 {
		t.Fatalf("two-second delta was not charged as two seconds: %+v", s)
	}
	s = SampleInterval(p, s, 1004, 2, 100, true)
	if s.Used != 2 || s.LastSample != 1004 {
		t.Fatalf("below-threshold rate was charged: %+v", s)
	}
	s = SampleInterval(p, s, 1007, 2, 400, true)
	if s.Used != 2 || s.Gaps != 1 {
		t.Fatalf("mismatched interval was charged instead of marked as a gap: %+v", s)
	}
}

func TestStalePreviousDaySampleIsNotChargedToNewDay(t *testing.T) {
	p := testPolicy()
	p.Clock = ClockTraffic
	p.DailySeconds, p.SessionSeconds, p.RestSeconds = 10, 0, 0
	midnight := time.Date(2026, 5, 4, 16, 0, 0, 0, time.UTC).Unix()
	s := Sample(p, State{}, midnight-2, 0, true)
	s = Sample(p, s, midnight-1, 500, true)
	if s.Used != 1 || s.Day != date(midnight-1) {
		t.Fatalf("previous day setup failed: %+v", s)
	}
	s = Tick(p, s, midnight)
	if s.Used != 0 || s.Day != date(midnight) {
		t.Fatalf("midnight tick did not roll the day: %+v", s)
	}
	stale := Sample(p, s, midnight-1, 500, true)
	if stale.Used != 0 || stale.Day != date(midnight) || stale.LastSample != 0 {
		t.Fatalf("queued previous-day sample charged the new day: %+v", stale)
	}
	current := Sample(p, stale, midnight, 500, true)
	if current.Used != 0 {
		t.Fatalf("new day's first sample must be a baseline: %+v", current)
	}
	current = Sample(p, current, midnight+1, 500, true)
	if current.Used != 1 {
		t.Fatalf("new day did not resume accounting: %+v", current)
	}
}

func TestForwardClockCorrectionRealignsDay(t *testing.T) {
	p := testPolicy()
	p.Clock = ClockTraffic
	p.DailySeconds, p.SessionSeconds, p.RestSeconds = 10, 0, 0
	first := time.Date(2026, 5, 1, 12, 0, 0, 0, beijing).Unix()
	s := Sample(p, State{}, first, 500, true)
	s = Sample(p, s, first+1, 500, true)
	if s.Used != 1 || s.Day != date(first) {
		t.Fatalf("setup: %+v", s)
	}
	ahead := first + 24*60*60
	s = Tick(p, s, ahead)
	if s.Day != date(ahead) || s.Used != 0 {
		t.Fatalf("forward jump did not roll: %+v", s)
	}
	back := first + 10
	s = Tick(p, s, back)
	if s.Day != date(back) || s.Used != 0 {
		t.Fatalf("backward correction left a future day: %+v", s)
	}
	realMidnight := first + 12*60*60
	s = Tick(p, s, realMidnight)
	if s.Day != date(realMidnight) || s.Used != 0 {
		t.Fatalf("real midnight did not reset: %+v", s)
	}
}

func TestVideoLimitsAndReset(t *testing.T) {
	p := testPolicy()
	p.Clock, p.VideoApp, p.VideoGapSeconds = ClockTraffic, p.Apps[0], 120
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	s := State{Day: date(1000), Used: 56, SessionUsed: 27, LastSample: 1000, LastCharged: 1000}
	s, n := CreditGap(p, s, 1000, 20)
	if !s.Pending || n != 3 || s.Used != 59 || s.SessionUsed != 30 || s.EstimatedSession != 3 || s.EstimatedToday != 3 {
		t.Fatalf("session limit not enforced: %+v", s)
	}
	s = Confirm(p, s, 1000)
	s, err := EndRest(p, s, s.RestUntil, 1003)
	if err != nil || s.EstimatedSession != 0 || s.EstimatedToday != 3 || s.Used != 59 {
		t.Fatal("manual resume changed the daily estimate")
	}
	s.Used, s.LastSample, s.LastCharged = 89, 1010, 1010
	s, n = CreditGap(p, s, 1010, 20)
	if n != 1 || s.Used != 90 || s.EstimatedToday != 4 || Reason(p, s, 1010) != "daily" {
		t.Fatalf("daily limit not enforced: %+v", s)
	}
	s = Tick(p, s, 1010+86400)
	if s.EstimatedToday != 0 || s.EstimatedSession != 0 || s.Used != 0 {
		t.Fatal("day rollover retained exhausted quota")
	}
}
