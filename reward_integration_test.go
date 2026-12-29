package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/ikuai"
	"lansteward/internal/meter"
	"lansteward/internal/quota"
)

func rewardPlan() *quota.Plan {
	return &quota.Plan{
		Mode: "allow", Cap: 900, Windows: []quota.Period{},
		Rules: []quota.RewardRule{{ID: "morning", Title: "早间视频", Enabled: true, App: "Video",
			Period: quota.Period{Weekdays: []int{1, 2, 3, 4, 5, 6, 7}, Start: 0, End: 1440}, Threshold: 2, Seconds: 600, Target: quota.Both}},
	}
}

func TestPlanScheduleAndCreditBoundaries(t *testing.T) {
	p := nativeTestAllowance().Policy
	p.Plan = rewardPlan()
	p.Plan.Windows = []quota.Period{{Weekdays: []int{6}, Start: 8 * 60, End: 10 * 60}, {Weekdays: []int{6}, Start: 17 * 60, End: 19 * 60}, {Date: "2026-12-26", Start: 9 * 60, End: 11 * 60}}
	at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.FixedZone("CN", 28800)).Unix()
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset  int64
		blocked bool
	}{{-1, true}, {0, false}, {7199, false}, {7200, true}, {9 * 3600, true}, {86400, false}, {-7*86400 + 3600, true}, {-7*86400 + 8*3600, false}} {
		now := at + tc.offset
		_, deny := scopeOf([]allowance{{Policy: p}}, now)
		if deny[appKey{p.Clients[0], "Video"}] != tc.blocked {
			t.Fatalf("wrong schedule at %d", tc.offset)
		}
	}
	p.Plan.Mode = "block"
	if quota.Reason(p, quota.State{}, at) != "schedule" || quota.Sample(p, quota.State{LastSample: at - 1}, at, 9999, true).Used != 0 {
		t.Fatal("restricted window charged")
	}
	p.Plan.Mode = "allow"
	p.Plan.Rules[0].Period = quota.Period{Date: "2026-12-26", Start: 9 * 60, End: 9*60 + 1}
	observe := observed{valid: true, payload: map[appKey]counts{{p.Clients[0], "Video"}: {connection: 10000}}}
	before := allowance{Policy: p, State: quota.Sample(p, quota.State{}, at, 0, true)}
	first, live := samplePolicy(before, observe, at+1, activity{})
	if first.State.Rewards == nil || first.State.Rewards.Progress[0].Seconds != 1 {
		t.Fatal("missing first confirmed second")
	}
	late := first
	late.State.LastSample = at + 59
	late, _ = samplePolicy(late, observe, at+60, live)
	if quota.Limits(p, late.State).Bonus != 0 {
		t.Fatal("the cutoff is exclusive")
	}
	first.State.Used = p.DailySeconds - 1
	first.State.SessionUsed = p.SessionSeconds - 1
	awarded, _ := samplePolicy(first, observe, at+2, live)
	if awarded.State.Pending || quota.Reason(p, awarded.State, at+2) != "" || quota.Limits(p, awarded.State) != (quota.Totals{Daily: 4200, Session: 900, Bonus: 600}) {
		t.Fatalf("final qualifying second did not extend both limits: %+v", awarded.State)
	}
	if len(first.State.Rewards.Entries) != 0 || first.State.Rewards.Progress[0].Seconds != 1 {
		t.Fatal("mutated previous checkpoint")
	}
	s := quota.Restart(p, awarded.State, at+10)
	if quota.Reason(p, s, at+7200) != "schedule" {
		t.Fatal("bonus bypassed hard cutoff")
	}
	s = quota.Confirm(p, quota.Rest(p, s, at+12), at+12)
	if quota.Reason(p, s, at+13) != "rest" || quota.Limits(p, s).Session != p.SessionSeconds || quota.Limits(p, s).Daily != 4200 {
		t.Fatal("session extension leaked past break")
	}
	if s = quota.Tick(p, s, at+86400); s.Used != 0 || quota.Limits(p, s).Bonus != 0 || len(s.Rewards.Progress) != 0 || len(s.Rewards.Entries) != 1 {
		t.Fatal("midnight did not clear only today's benefits")
	}
}

func TestRewardEditsAndRestart(t *testing.T) {
	t.Chdir(t.TempDir())
	const ip, app, host = "192.0.2.42", "腾讯视频", "play.example.org"
	idx, err := compile(seed(), map[string]string{host: app})
	if err != nil {
		t.Fatal(err)
	}
	lan := netip.MustParsePrefix("192.0.2.9/24")
	s := &service{cfg: settings{Config: gateway.Config{Address: lan.String(), Clients: []string{ip}}}, index: idx,
		usage: &usageState{mode: "packet", lan: lan, flows: make(map[meter.Pair]lease), activity: make(map[string]activity)}}
	handler := s.handler()
	request := func(action string, body any, status int) usageView {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://"+console+"/api/quotas/"+action, bytes.NewReader(b))
		req.Header.Set("Origin", "http://"+console)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LAN-Steward", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s returned %d: %s", action, w.Code, w.Body.String())
		}
		if status != 200 {
			return usageView{}
		}
		var view quotaView
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view.Policies[0]
	}
	plan := rewardPlan()
	p := quota.Policy{Clients: []string{ip}, Apps: []string{app}, DailySeconds: 3600, SessionSeconds: 900, RestSeconds: 60, Clock: quota.ClockTraffic, ThresholdBPS: 100, Enabled: true, Plan: plan}
	request("save", p, 409)
	plan.Rules[0].App = app
	created := request("save", p, 200)
	p = created.Policy
	p.Plan = nil
	p.DailySeconds = 3700
	edited := request("save", p, 200)
	if !reflect.DeepEqual(edited.Policy.Plan, plan) {
		t.Fatal("older client erased the plan")
	}
	p.Plan = rewardPlan()
	request("save", p, 409)
	p.Plan = plan
	moment := time.Now().Unix() - 8
	if !sameBeijingDay(moment, time.Now().Unix()) {
		moment += 8
	}
	pair := meter.Pair{Client: ip, Remote: "198.51.100.70"}
	s.observe(ip, host, netip.MustParseAddr(pair.Remote), 300)
	row := meter.Row{Pair: pair, MAC: "02:00:00:00:00:42", Bytes: 2000}
	for _, sec := range []int64{0, 1, 1, 2, 3, 4} {
		at := moment + sec
		if err := s.advance(&meter.Sample{At: at, OK: true, Rows: []meter.Row{row}}, at); err != nil {
			t.Fatal(err)
		}
	}
	view := s.usageView().Policies[0]
	if view.State.Rewards == nil || len(view.State.Rewards.Entries) != 1 || view.TimePlan.Bonus != 600 || view.State.Used != 4 {
		t.Fatalf("duplicate or missing reward: %+v", view)
	}
	raw, err := os.ReadFile(quotaFile)
	if err != nil {
		t.Fatal(err)
	}
	var disk checkpoint
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(disk.Items[0], s.usage.items[0]) {
		t.Fatal("usage and credit did not persist together")
	}
	s.usage.items = disk.Items
	s.usage.items[0].State = quota.Restart(p, disk.Items[0].State, moment+5)
	target := map[string]any{"id": p.ID, "if_match": view.TimePlan.Version, "day": view.State.Day, "title": "完成阅读", "target": "daily", "request_id": "test-request", "seconds": 600}
	request("reward", target, 409)
	target["seconds"] = 300
	given := request("reward", target, 200)
	request("reward", target, 409)
	target["if_match"] = given.TimePlan.Version
	request("reward", target, 409)
	if given.TimePlan.Bonus != 900 || given.TimePlan.Daily != 4600 || given.TimePlan.Session != 1500 {
		t.Fatal("manual award did not respect target")
	}
	if b := given.TimePlan; b.DailyBonus != 900 || b.SessionBonus != 600 || b.Remaining == nil || *b.Remaining != 4596 {
		t.Fatal("combined and daily credits must not be counted twice")
	}
	cancel := map[string]any{"id": p.ID, "if_match": given.TimePlan.Version, "day": given.State.Day, "grant_id": given.State.Rewards.Entries[0].ID}
	revoked := request("revoke", cancel, 200)
	request("revoke", cancel, 409)
	if revoked.TimePlan.Bonus != 300 || revoked.State.Used != 4 || revoked.TimePlan.Session != 900 || revoked.State.Rewards.Entries[0].Revoked == 0 {
		t.Fatal("revocation lost usage or did not end benefit")
	}
	future := time.Now().Unix() + 10
	a := s.usage.items[0]
	a.State.LastSample = future - 1
	a, _ = samplePolicy(a, observed{valid: true, payload: map[appKey]counts{{ip, app}: {dns: 1000}}}, future, activity{})
	if len(a.State.Rewards.Entries) != 2 {
		t.Fatal("revoked rule triggered again")
	}
	deduct := map[string]any{"id": p.ID, "day": revoked.State.Day, "effective_day": revoked.TimePlan.Tomorrow, "title": "晚睡", "seconds": 600, "request_id": "next"}
	request("penalty", deduct, 400)
	deduct["if_match"] = revoked.TimePlan.Version
	scheduled := request("penalty", deduct, 200)
	request("penalty", deduct, 409)
	deduct["if_match"] = scheduled.TimePlan.Version
	request("penalty", deduct, 409)
	if scheduled.TimePlan.TomorrowDaily != 3100 || scheduled.TimePlan.Daily != 4000 || scheduled.TimePlan.Penalty != 0 {
		t.Fatal("tomorrow changed today's allowance", scheduled.TimePlan)
	}
	deduct["effective_day"], deduct["request_id"], deduct["seconds"] = revoked.State.Day, "now", 61
	request("penalty", deduct, 409)
	deduct["seconds"] = 600
	lower := request("penalty", deduct, 200)
	if b := lower.TimePlan; b.DailyBonus != 300 || b.SessionBonus != 0 || b.Remaining == nil || *b.Remaining != 3396 || b.TomorrowPenalty != 600 {
		t.Fatal("revoked or scheduled adjustment changed the current balance")
	}
	if lower.TimePlan.Daily != 3400 || lower.TimePlan.Penalty != 600 || lower.TimePlan.Bonus != 300 || lower.State.Used != 4 || lower.TimePlan.Session != 900 {
		t.Fatal("deduction changed a reward, session or metered time", lower.TimePlan)
	}
	raw, err = os.ReadFile(quotaFile)
	if err != nil || json.Unmarshal(raw, &disk) != nil || !reflect.DeepEqual(disk.Items[0].State.Rewards, lower.State.Rewards) {
		t.Fatal("penalties missing from durable checkpoint", err)
	}
	undo := map[string]any{"id": p.ID, "if_match": lower.TimePlan.Version, "day": lower.State.Day, "penalty_id": "penalty-next"}
	unscheduled := request("revoke-penalty", undo, 200)
	if unscheduled.TimePlan.TomorrowDaily != p.DailySeconds || unscheduled.TimePlan.Daily != 3400 {
		t.Fatal("revoking tomorrow changed today")
	}
	undo["if_match"] = unscheduled.TimePlan.Version
	request("revoke-penalty", undo, 409)
	undo["penalty_id"] = "penalty-now"
	restored := request("revoke-penalty", undo, 200)
	if restored.TimePlan.Daily != 4000 || restored.State.Used != 4 || restored.State.Rewards.Penalties[1].Revoked == 0 {
		t.Fatal("today's daily limit was not restored")
	}
	t.Setenv("STEWARD_OBSERVE_ONLY", "true")
	request("reward", target, 403)
	request("penalty", deduct, 403)
	request("revoke-penalty", undo, 403)
	request("save", p, 409)
}

func TestPenaltyAcrossMidnightAndEnforcement(t *testing.T) {
	p := nativeTestAllowance().Policy
	at := time.Date(2026, 12, 31, 15, 59, 55, 0, time.UTC).Unix()
	s := quota.Tick(p, quota.State{Used: 180, SessionUsed: 90}, at)
	d := quota.Deduction{Key: "today", Day: s.Day, EffectiveDay: s.Day, Title: "延迟休息", Seconds: p.DailySeconds - 60}
	invalid := d
	invalid.EffectiveDay = "2027-01-02"
	if got, err := quota.Deduct(p, s, at, invalid); err == nil || got != s {
		t.Fatal("accepted a deduction after tomorrow")
	}
	inactive := p
	inactive.Enabled = false
	if got, err := quota.Deduct(inactive, s, at, d); err == nil || got != s {
		t.Fatal("changed a disabled quota")
	}
	unbounded := p
	unbounded.DailySeconds = 0
	if got, err := quota.Deduct(unbounded, s, at, d); err == nil || got != s {
		t.Fatal("changed a session-only policy")
	}
	lower, err := quota.Deduct(p, s, at, d)
	if b := quota.BalanceAt(p, lower, at); b.Remaining == nil || *b.Remaining != 0 || b.Daily != 60 || lower.Used != 180 {
		t.Fatal("deduction below time used must leave zero, preserving measured usage")
	}
	if b := quota.BalanceAt(unbounded, s, at); b.Remaining != nil {
		t.Fatal("unlimited daily quota must have no daily remainder")
	}
	if err != nil || quota.Reason(p, lower, at) != "daily" || lower.Used != s.Used || lower.SessionUsed != s.SessionUsed {
		t.Fatal("exhausted daily limit not enforced", lower, err)
	}
	d.Key, d.EffectiveDay, d.Seconds = "next", "2027-01-01", p.DailySeconds
	scheduled, err := quota.Deduct(p, lower, at, d)
	if err != nil || len(lower.Rewards.Penalties) != 1 {
		t.Fatal("failed to schedule a full-day deduction immutably", err)
	}
	d.Key, d.Seconds = "excess", 60
	if got, err := quota.Deduct(p, scheduled, at, d); err == nil || got != scheduled {
		t.Fatal("overdrew tomorrow's allowance")
	}
	day := quota.Restart(p, scheduled, at+5)
	_, denied := scopeOf([]allowance{{Policy: p, State: day}}, at+5)
	if day.Used != 0 || day.SessionUsed != 0 || quota.Limits(p, day).Daily != 0 || !denied[appKey{p.Clients[0], p.Apps[0]}] || quota.Reason(p, day, at+5) != "daily" {
		t.Fatal("zero limit became unlimited after restart", day)
	}
	if _, err := quota.RevokePenalty(p, day, at+5, day.Day, "penalty-today"); err == nil {
		t.Fatal("revoked an expired deduction")
	}
	d.Key, d.Seconds = "stale", 60
	if _, err := quota.Deduct(p, day, at+5, d); err == nil {
		t.Fatal("accepted previous day's edit")
	}
	g, err := quota.Give(p, day, at+6, quota.Award{Key: "read", Day: day.Day, Title: "阅读", Target: quota.Daily, Seconds: 300})
	if err != nil || quota.Limits(p, g).Daily != 300 || quota.Reason(p, g, at+6) != "" {
		t.Fatal("reward could not lift a zero allowance", err)
	}
	undo, err := quota.RevokePenalty(p, g, at+7, g.Day, "penalty-next")
	if err != nil || quota.Limits(p, undo).Daily != p.DailySeconds+300 || g.Rewards.Penalties[1].Revoked != 0 {
		t.Fatal("could not undo an active scheduled deduction independently", err)
	}
	after := quota.Tick(p, g, at+5+86400)
	if quota.Limits(p, after).Daily != p.DailySeconds || len(after.Rewards.Penalties) != 2 {
		t.Fatal("benefit or deduction leaked into the third day")
	}
}

func TestFreshRewardAfterMidnightBreak(t *testing.T) {
	p := nativeTestAllowance().Policy
	p.Plan = rewardPlan()
	midnight := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC).Unix()
	active := observed{valid: true, payload: map[appKey]counts{{p.Clients[0], "Video"}: {connection: 10000}}}
	a := allowance{Policy: p, State: quota.Sample(p, quota.State{}, midnight-5, 0, true)}
	a, live := samplePolicy(a, active, midnight-4, activity{})
	a, live = samplePolicy(a, active, midnight-3, live)
	a.State = quota.Confirm(p, quota.Rest(p, a.State, midnight-2), midnight-2)
	if a.State.RestUntil != midnight || quota.Limits(p, a.State).Bonus != 600 {
		t.Fatal("missing prior day's award or break")
	}
	a.State = quota.Tick(p, a.State, midnight)
	a, live = samplePolicy(a, active, midnight, live)
	a, live = samplePolicy(a, active, midnight+1, live)
	if a.State.SessionUsed != 1 || quota.Limits(p, a.State).Bonus != 0 || a.State.Rewards.Progress[0].Seconds != 1 {
		t.Fatal("stale session or reward progress after midnight", a.State)
	}
	a, _ = samplePolicy(a, active, midnight+2, live)
	if a.State.Used != 2 || quota.Limits(p, a.State).Session != p.SessionSeconds+600 || len(a.State.Rewards.Entries) != 2 {
		t.Fatal("today's new qualifying samples did not earn a fresh session", a.State)
	}
}

func TestFixedDeadlineAndBonusExpiry(t *testing.T) {
	p := nativeTestAllowance().Policy
	p.Clock, p.VideoApp, p.VideoGapSeconds = quota.ClockElapsed, "", 0
	at := time.Date(2026, 11, 2, 15, 59, 0, 0, time.UTC).Unix()
	s := quota.Sample(p, quota.State{}, at, 1000, true)
	award := quota.Award{Key: "one", Title: "阅读", Day: s.Day, Seconds: 600, Target: quota.Both}
	g, err := quota.Give(p, s, at+10, award)
	if err != nil || g.Deadline != s.Deadline+600 || g.SessionUsed != 10 {
		t.Fatal(g, err)
	}
	undo, err := quota.Revoke(p, g, at+15, g.Day, g.Rewards.Entries[0].ID)
	if err != nil || undo.Deadline != s.Deadline || undo.SessionUsed != 15 {
		t.Fatal(undo, err)
	}
	midnight := quota.Restart(p, g, at+60)
	if midnight.Deadline != 0 || midnight.SessionUsed != 0 || quota.Limits(p, midnight).Bonus != 0 || midnight.Rewards.Entries[0].SessionEnded == 0 {
		t.Fatal("expired session or bonus carried to the new day", midnight)
	}
	fresh := quota.Sample(p, midnight, at+61, 1000, true)
	if fresh.Deadline != at+61+p.SessionSeconds {
		t.Fatal("new day did not start with a full session", fresh)
	}
}

func TestPlanScopeUsesVerifiedProtocolsAndGroups(t *testing.T) {
	p := nativeTestAllowance().Policy
	p.Apps = []string{"Obsolete"}
	index, err := compile(seed(), nil)
	if err != nil {
		t.Fatal(err)
	}
	app := index.names["腾讯视频"]
	if app.Name == "" || app.Category == "" {
		t.Fatal("missing test category")
	}
	n := &nativeTimer{}
	n.view.Protocols = []string{"Exact", app.Category}
	n.Groups = []ikuai.Group{{Name: "Group", Members: []string{"Member", "Exact"}}}
	if rewardApps(p, n, index) != nil {
		t.Fatal("unverified selectors")
	}
	n.view.Confirmed = true
	names := rewardApps(p, n, index)
	if !slices.Contains(names, app.Name) || !slices.Contains(names, "Exact") || !slices.Contains(names, "Member") || slices.Contains(names, "Obsolete") || slices.Contains(names, app.Category) {
		t.Fatal("wrong eligible names", names)
	}
}

func TestRewardBreakAndCapAreIndependentOfAvailableMinutes(t *testing.T) {
	p := nativeTestAllowance().Policy
	p.Plan = rewardPlan()
	p.Plan.Cap = 600
	at := int64(1797120000)
	start := quota.Tick(p, quota.State{}, at)
	gift := quota.Award{Key: "one", Title: "今天阅读", Seconds: 600, Target: quota.Session, Day: start.Day}
	g, err := quota.Give(p, start, at, gift)
	if err != nil {
		t.Fatal(err)
	}
	s := quota.Confirm(p, quota.Rest(p, g, at+1), at+1)
	if s.RestUntil != at+1+p.RestSeconds || quota.Limits(p, s).Bonus != 600 || quota.Limits(p, s).Session != p.SessionSeconds {
		t.Fatal("session reward crossed the break")
	}
	if _, err := quota.Revoke(p, s, at+2, s.Day, s.Rewards.Entries[0].ID); err == nil {
		t.Fatal("an expired session reward was refunded")
	}
	gift.Key = "two"
	if _, err := quota.Give(p, s, at+3, gift); err == nil {
		t.Fatal("granted session time during rest")
	}
	base := quota.Sample(p, s, s.RestUntil, 0, true)
	item := allowance{Policy: p, State: base}
	o := observed{valid: true, payload: map[appKey]counts{{p.Clients[0], "Video"}: {connection: 2000}}}
	for _, n := range []int64{1, 2, 3} {
		item, _ = samplePolicy(item, o, s.RestUntil+n, activity{})
	}
	if len(item.State.Rewards.Entries) != 1 || len(item.State.Rewards.Progress) != 1 || item.State.Rewards.Progress[0].Reason == "" || item.State.Used != 3 {
		t.Fatal("automatic awards bypassed a spent cap or lost the reason", item.State.Rewards)
	}
	gift.Target = quota.Daily
	if _, err := quota.Give(p, item.State, s.RestUntil+4, gift); err == nil {
		t.Fatal("manual awards bypassed a spent cap")
	}
}

func TestOnlyTimeWindowsAndInvalidSchedules(t *testing.T) {
	p := nativeTestAllowance().Policy
	p.DailySeconds, p.SessionSeconds, p.RestSeconds = 0, 0, 0
	p.Plan = &quota.Plan{Mode: "block", Cap: 600, Windows: []quota.Period{{Weekdays: []int{1, 2, 3, 4, 5, 6, 7}, Start: 0, End: 1440}}}
	at := int64(1797120000)
	if err := quota.Validate(p); err != nil {
		t.Fatal(err)
	}
	if quota.Reason(p, quota.State{}, at) != "schedule" {
		t.Fatal("missing schedule-only restriction")
	}
	if err := quota.ValidateObservation(p); err == nil {
		t.Fatal("schedule applied in observation mode")
	}
	p.Enabled = false
	if quota.Reason(p, quota.State{}, at) != "" {
		t.Fatal("disabled schedule applied")
	}
	p.Enabled = true
	for _, bad := range []quota.Period{
		{Weekdays: []int{0}, End: 120}, {Weekdays: []int{1, 1}, End: 120}, {Date: "2027-02-29", End: 120},
		{Date: "2026-12-24", Weekdays: []int{2}, End: 120}, {Weekdays: []int{3}, Start: 1300, End: 60},
		{Weekdays: []int{5}, Start: 100, End: 121},
	} {
		plan := *p.Plan
		plan.Windows = append(slices.Clone(plan.Windows), bad)
		broken := p
		broken.Plan = &plan
		if quota.Validate(broken) == nil {
			t.Fatalf("accepted invalid or overlapping period: %+v", bad)
		}
	}
}
