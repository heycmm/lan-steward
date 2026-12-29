package quota

import (
	"errors"
	"fmt"
	"slices"
)

const (
	maxGrantsPerDay = 32
	maxHistory      = 96
)

type Grant struct {
	ID           string `json:"id"`
	Day          string `json:"day"`
	At           int64  `json:"at"`
	Title        string `json:"title"`
	App          string `json:"app,omitempty"`
	RuleID       string `json:"rule_id,omitempty"`
	Seconds      int64  `json:"seconds"`
	Target       string `json:"target"`
	Revoked      int64  `json:"revoked_at,omitempty"`
	SessionEnded int64  `json:"session_ended_at,omitempty"`
}

type Progress struct {
	Reason  string `json:"reason,omitempty"`
	RuleID  string `json:"rule_id"`
	Seconds int64  `json:"seconds"`
}

// Published ledgers are immutable. A failed checkpoint must never expose a
// credit, a revocation or progress via a shared backing array.
type Ledger struct {
	Entries   []Grant    `json:"entries"`
	Penalties []Penalty  `json:"penalties,omitempty"`
	Progress  []Progress `json:"progress"`
	LastEvent int64      `json:"last_event"`
}

func (s State) entries() []Grant {
	if s.Rewards == nil {
		return nil
	}
	return s.Rewards.Entries
}

func (s State) ledgerCopy() Ledger {
	if s.Rewards == nil {
		return Ledger{}
	}
	return Ledger{Entries: slices.Clone(s.Rewards.Entries), Penalties: slices.Clone(s.Rewards.Penalties), Progress: slices.Clone(s.Rewards.Progress), LastEvent: s.Rewards.LastEvent}
}

type Totals struct {
	Daily   int64 `json:"daily_seconds"`
	Session int64 `json:"session_seconds"`
	Bonus   int64 `json:"bonus_seconds"`
	Penalty int64 `json:"penalty_seconds"`
}

func Limits(p Policy, s State) Totals {
	return grossLimits(p, s).afterPenalty(s.PenaltySeconds(s.Day))
}

func (t Totals) afterPenalty(seconds int64) Totals {
	t.Penalty = seconds
	t.Daily = max(0, t.Daily-seconds)
	return t
}

// Balance separates the award budget already spent from the credits still
// extending each limit. An absent remainder means no daily cap, never zero.
type Balance struct {
	Totals
	DailyBonus      int64  `json:"daily_bonus_seconds"`
	SessionBonus    int64  `json:"session_bonus_seconds"`
	Remaining       *int64 `json:"daily_remaining_seconds,omitempty"`
	Tomorrow        string `json:"tomorrow"`
	TomorrowDaily   int64  `json:"tomorrow_daily_seconds"`
	TomorrowPenalty int64  `json:"tomorrow_penalty_seconds"`
}

// BalanceAt uses the same ticked state as the usage and enforcement snapshot.
func BalanceAt(p Policy, s State, now int64) Balance {
	gross := grossLimits(p, s)
	tomorrow := Tomorrow(now)
	next := s.PenaltySeconds(tomorrow)
	b := Balance{
		Totals:     gross.afterPenalty(s.PenaltySeconds(s.Day)),
		DailyBonus: gross.Daily - p.DailySeconds, SessionBonus: gross.Session - p.SessionSeconds,
		Tomorrow: tomorrow, TomorrowDaily: max(0, p.DailySeconds-next), TomorrowPenalty: next,
	}
	if p.DailySeconds > 0 {
		left := max(0, b.Daily-s.Used)
		b.Remaining = &left
	}
	return b
}

func grossLimits(p Policy, s State) Totals {
	out := Totals{Daily: p.DailySeconds, Session: p.SessionSeconds}
	for _, g := range s.entries() {
		if g.Day != s.Day || g.Revoked != 0 {
			continue
		}
		out.Bonus += g.Seconds
		if g.Target != Session && p.DailySeconds > 0 {
			out.Daily += g.Seconds
		}
		if g.Target != Daily && p.SessionSeconds > 0 && g.SessionEnded == 0 {
			out.Session += g.Seconds
		}
	}
	out.Daily = min(out.Daily, int64(daySeconds))
	out.Session = min(out.Session, int64(daySeconds))
	return out
}

func endSessionBonus(s State, now int64) State {
	var next *Ledger
	for i, g := range s.entries() {
		if g.Target == Daily || g.SessionEnded != 0 || g.Revoked != 0 || g.Day != s.Day {
			continue
		}
		if next == nil {
			copy := s.ledgerCopy()
			next = &copy
		}
		next.Entries[i].SessionEnded = now
	}
	if next != nil {
		s.Rewards = next
	}
	return s
}

func resetProgress(s State) State {
	if s.Rewards != nil && len(s.Rewards.Progress) > 0 {
		l := *s.Rewards
		l.Progress = nil
		s.Rewards = &l
	}
	return s
}

func retainProgress(s State, old, next Policy) State {
	if s.Rewards == nil || len(s.Rewards.Progress) == 0 {
		return s
	}
	if old.Plan == nil || next.Plan == nil || !slices.Equal(old.Clients, next.Clients) || !slices.Equal(old.Apps, next.Apps) {
		return resetProgress(s)
	}
	book := s.ledgerCopy()
	book.Progress = slices.DeleteFunc(book.Progress, func(pr Progress) bool {
		byID := func(r RewardRule) bool { return r.ID == pr.RuleID }
		i, j := slices.IndexFunc(old.Plan.Rules, byID), slices.IndexFunc(next.Plan.Rules, byID)
		if i < 0 || j < 0 {
			return true
		}
		a, b := old.Plan.Rules[i], next.Plan.Rules[j]
		return a.App != b.App || a.Threshold != b.Threshold || a.Period.Date != b.Period.Date || !slices.Equal(a.Period.Weekdays, b.Period.Weekdays) || a.Period.Start != b.Period.Start || a.Period.End != b.Period.End
	})
	s.Rewards = &book
	return s
}

func addGrant(s State, g Grant) State {
	book := s.ledgerCopy()
	if len(book.Entries) >= maxHistory {
		book.Entries = slices.Clone(book.Entries[len(book.Entries)-maxHistory+1:])
	}
	book.Entries = append(book.Entries, g)
	book.LastEvent = g.At
	s.Rewards = &book
	return s
}

func checkGrant(p Policy, s State, now int64, g Grant) error {
	if !p.Enabled || g.Day != s.Day || g.Day != date(now) || s.Rewards != nil && now < s.Rewards.LastEvent {
		return errors.New("配额未启用或日期已变化，请刷新后核对")
	}
	if err := validateAward(p, g.Seconds, g.Target, g.Title); err != nil {
		return err
	}
	count := 0
	for _, v := range s.entries() {
		if v.ID == g.ID {
			return errors.New("这笔奖励已处理，请刷新核对记录")
		}
		if v.Day == s.Day {
			count++
		}
	}
	if count >= maxGrantsPerDay {
		return errors.New("本配额今日已达到 32 笔奖励记录上限")
	}
	t := grossLimits(p, s)
	if t.Bonus+g.Seconds > BonusCap(p) {
		return errors.New("今日加时余额不足，未发放奖励")
	}
	if g.Target != Session && t.Daily+g.Seconds > daySeconds || g.Target != Daily && t.Session+g.Seconds > daySeconds {
		return errors.New("加时后的上限不能超过 24 小时")
	}
	return nil
}

// Retain the measured/elapsed time, changing only an active timer's remainder.
func recalculate(p Policy, s State, now int64) State {
	if s.Deadline > 0 {
		s.Deadline = now + max(0, Limits(p, s).Session-s.SessionUsed)
	}
	return Tick(p, s, now)
}

type Award struct {
	Key     string `json:"request_id"`
	Day     string `json:"day"`
	Title   string `json:"title"`
	Seconds int64  `json:"seconds"`
	Target  string `json:"target"`
}

func Give(p Policy, s State, now int64, a Award) (State, error) {
	if !validKey.MatchString(a.Key) {
		return s, errors.New("请提供本次奖励的唯一请求编号")
	}
	next := Tick(p, s, now)
	g := Grant{ID: "manual-" + a.Key, Day: a.Day, At: now, Title: a.Title, Seconds: a.Seconds, Target: a.Target}
	if err := checkGrant(p, next, now, g); err != nil {
		return s, err
	}
	if g.Target != Daily && (next.Pending || next.RestUntil > 0) {
		return s, errors.New("休息期间不能延长本段，请选择今日总额")
	}
	return recalculate(p, addGrant(next, g), now), nil
}

func Revoke(p Policy, s State, now int64, day, id string) (State, error) {
	next := Tick(p, s, now)
	for i, g := range next.entries() {
		if id == g.ID && g.Day == day && day == next.Day && g.Revoked == 0 && now >= next.Rewards.LastEvent && (g.Target != Session || g.SessionEnded == 0) {
			book := next.ledgerCopy()
			book.Entries[i].Revoked = now
			book.LastEvent = now
			next.Rewards = &book
			return recalculate(p, next, now), nil
		}
	}
	return s, errors.New("奖励已撤销、已过期或记录发生变化，请刷新核对")
}

// Earn only counts settled seconds attributable to the selected application.
// The confirming report must itself precede the cutoff. Neither a stale
// counter, a comparison trial nor a queued duplicate can issue a grant.
func Earn(p Policy, before, billed State, now, confirmed int64, evidence map[string]int64) State {
	if p.Plan == nil || len(p.Plan.Rules) == 0 || !p.Enabled || before.Day != billed.Day || before.LastCharged >= now ||
		billed.LastCharged != now || billed.LastSample != now || billed.Gap || billed.Used <= before.Used ||
		billed.Rewards != nil && billed.Rewards.LastEvent > now {
		return billed
	}
	d := dayAt(now)
	if d.date != billed.Day {
		return billed
	}
	// Settle only the authorized prefix first. When it unlocks a bonus,
	// the same verified interval can continue up to the new limits. Each
	// pass consumes disjoint seconds and requires a newly issued grant.
	s := billed
	var start int64
	for {
		end := s.Used - before.Used
		var granted bool
		s, granted = advanceGoals(p, s, d, now, start, end, evidence)
		if !granted {
			return s
		}
		// A last-second award may avert a break triggered by this sample,
		// never one requested or confirmed before it.
		if !before.Pending && s.Pending && s.SessionUsed < Limits(p, s).Session {
			s.Pending = false
		}
		if p.Clock == ClockElapsed && before.Deadline > now && !s.Pending && !exhausted(p, s) {
			s.Deadline = before.Deadline
		}
		s = recalculate(p, s, now)
		if confirmed <= end || confirmed > 300 || s.Pending || s.RestUntil > 0 || exhausted(p, s) {
			return s
		}
		start = end
		if billed.EstimatedToday > before.EstimatedToday {
			s, _ = creditEstimate(p, s, now, confirmed-end)
		} else {
			s = chargeMeasured(p, s, now, confirmed-end)
		}
		if s.Used == before.Used+end {
			return s
		}
	}
}

func advanceGoals(p Policy, s State, d calendar, now, start, end int64, evidence map[string]int64) (State, bool) {
	var changed bool
	for _, rule := range p.Plan.Rules {
		w := rule.Period
		if !rule.Enabled || evidence[rule.App] <= 0 || !w.applies(d) || !w.contains(d.minute) {
			continue
		}
		if slices.ContainsFunc(s.entries(), func(g Grant) bool { return g.Day == s.Day && g.RuleID == rule.ID }) {
			continue
		}
		count := min(evidence[rule.App], end, now-d.midnight-int64(w.Start)*60+1) - start
		if count <= 0 {
			continue
		}
		book := s.ledgerCopy()
		idx := slices.IndexFunc(book.Progress, func(v Progress) bool { return v.RuleID == rule.ID })
		if idx < 0 {
			idx = len(book.Progress)
			book.Progress = append(book.Progress, Progress{RuleID: rule.ID})
		}
		pr := &book.Progress[idx]
		pr.Seconds = min(rule.Threshold, pr.Seconds+count)
		book.LastEvent = now
		s.Rewards = &book
		if pr.Seconds < rule.Threshold {
			continue
		}
		g := Grant{ID: fmt.Sprintf("auto-%s-%s", s.Day, rule.ID), RuleID: rule.ID, Day: s.Day, At: now, Title: rule.Title, App: rule.App, Seconds: rule.Seconds, Target: rule.Target}
		if err := checkGrant(p, s, now, g); err != nil {
			pr.Reason = err.Error()
			continue
		}
		pr.Reason = ""
		s = addGrant(s, g)
		changed = true
	}
	return s, changed
}
