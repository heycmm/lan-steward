// Package quota accounts for one device's aggregate application traffic.
// All times are Unix seconds. No function reads the system clock or does I/O.
package quota

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"
)

const (
	ClockElapsed  = "elapsed"
	ClockTraffic  = "traffic"
	SampleSeconds = 1
	MaxSampleAge  = 3
	daySeconds    = 24 * 60 * 60
)

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

type Policy struct {
	Plan            *Plan    `json:"plan,omitempty"`
	VideoApp        string   `json:"video_app,omitempty"`
	VideoGapSeconds int64    `json:"video_gap_seconds,omitempty"`
	ID              string   `json:"id"`
	Clients         []string `json:"clients"`
	Apps            []string `json:"apps"`
	DailySeconds    int64    `json:"daily_seconds"`
	SessionSeconds  int64    `json:"session_seconds"`
	RestSeconds     int64    `json:"rest_seconds"`
	Clock           string   `json:"clock"`
	ThresholdBPS    int64    `json:"threshold_bps"`
	Enabled         bool     `json:"enabled"`
}

type State struct {
	Rewards          *Ledger `json:"rewards,omitempty"`
	EstimatedToday   int64   `json:"estimated_today"`
	EstimatedSession int64   `json:"estimated_session"`
	Used             int64   `json:"used"`
	SessionUsed      int64   `json:"session_used"`
	// Keep measured activity separate from wall time when switching clocks.
	ElapsedActive int64  `json:"elapsed_active,omitempty"`
	LastCharged   int64  `json:"last_charged"`
	Deadline      int64  `json:"deadline"`
	RestUntil     int64  `json:"rest_until"`
	Gaps          int64  `json:"gaps"`
	LastSample    int64  `json:"last_sample"`
	Day           string `json:"day"`
	Pending       bool   `json:"pending"`
	Frozen        bool   `json:"frozen"`
	Gap           bool   `json:"gap"`
}

func Validate(p Policy) error {
	if p.DailySeconds == 0 && p.SessionSeconds == 0 && (p.Plan == nil || len(p.Plan.Windows) == 0) {
		return errors.New("请设置每日上限、单次使用时长或使用时段")
	}
	return validateFields(p)
}

// ValidateObservation permits only unbounded activity counters.
func ValidateObservation(p Policy) error {
	if p.Plan != nil || p.DailySeconds != 0 || p.SessionSeconds != 0 || p.RestSeconds != 0 || p.Clock != ClockTraffic || p.VideoApp != "" {
		return errors.New("观察模式只允许无上限、无休息的活跃计时")
	}
	return validateFields(p)
}

func validateFields(p Policy) error {
	if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.ID) != p.ID {
		return errors.New("请提供有效的配额编号")
	}
	if len(p.Clients) == 0 || len(p.Apps) == 0 {
		return errors.New("请至少选择一个设备地址和一个应用")
	}
	clients := make(map[netip.Addr]bool)
	for _, raw := range p.Clients {
		ip, err := netip.ParseAddr(raw)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.As4()[0] == 0 || ip.As4()[0] >= 224 || clients[ip] {
			return errors.New("请填写不重复的设备 IPv4 单播地址")
		}
		clients[ip] = true
	}
	apps := make(map[string]bool)
	for _, name := range p.Apps {
		if name == "" || strings.TrimSpace(name) != name || apps[name] {
			return errors.New("应用名不可为空、重复或含首尾空格")
		}
		apps[name] = true
	}
	switch {
	case p.VideoApp != "" && (!apps[p.VideoApp] || p.Clock != ClockTraffic):
		return errors.New("连续观看估算只能用于当前配额中的应用和活跃流量模式")
	case p.VideoApp == "" && p.VideoGapSeconds != 0 || p.VideoApp != "" && (p.VideoGapSeconds < 1 || p.VideoGapSeconds > 180):
		return errors.New("请指定估算应用及 1 到 180 秒的确认窗口")
	case p.DailySeconds < 0 || p.DailySeconds > daySeconds || p.SessionSeconds < 0 || p.SessionSeconds > daySeconds || p.RestSeconds < 0 || p.RestSeconds > daySeconds:
		return errors.New("每日、分段和休息时长均应为 0 到 86400 秒")
	case (p.SessionSeconds == 0) != (p.RestSeconds == 0):
		return errors.New("单次使用时长和休息时长必须同时设置")
	case p.DailySeconds > 0 && p.SessionSeconds > p.DailySeconds:
		return errors.New("单次使用时长不可超过每日上限")
	case p.Clock != ClockElapsed && p.Clock != ClockTraffic && (p.Clock != "" || p.SessionSeconds > 0):
		return errors.New("请选择首次命中倒计时或累计活跃流量")
	case p.ThresholdBPS < 0 || p.ThresholdBPS > 1_000_000_000:
		return errors.New("活跃阈值应为 0 到 1000000000 字节每秒")
	}
	return validatePlan(p)
}

func exhausted(p Policy, s State) bool {
	return p.DailySeconds > 0 && s.Used >= Limits(p, s).Daily
}

func date(now int64) string {
	return time.Unix(now, 0).In(beijing).Format(time.DateOnly)
}

// Tick advances wall-clock deadlines without manufacturing a traffic sample.
// A backward clock correction must not grant a fresh daily allowance.
func Tick(p Policy, s State, now int64) State {
	if s.Deadline > 0 && p.Enabled {
		s.SessionUsed = max(s.SessionUsed, Limits(p, s).Session-max(0, s.Deadline-now))
	}
	if today := date(now); s.Day == "" {
		s.Day = today
	} else if today > s.Day {
		if exhausted(p, s) && !s.Pending && s.RestUntil == 0 {
			s.SessionUsed, s.ElapsedActive, s.Deadline, s.Frozen = 0, 0, 0, false
			s.EstimatedSession = 0
		}
		s = resetProgress(endSessionBonus(s, now))
		s.Day, s.Used, s.LastCharged = today, 0, 0
		if s.Deadline > 0 {
			s.Deadline = now + max(0, Limits(p, s).Session-s.SessionUsed)
		}
		s.EstimatedToday = 0
	} else if today < s.Day {
		// A forward clock correction followed by a backward correction must
		// not leave Day in the future and skip the next real midnight reset.
		// Re-align the label without granting a fresh allowance.
		s = resetProgress(endSessionBonus(s, now))
		s.Day = today
		if s.Deadline > 0 {
			s.Deadline = now + max(0, Limits(p, s).Session-s.SessionUsed)
		}
	}
	if s.RestUntil > 0 && now >= s.RestUntil {
		s.RestUntil, s.SessionUsed, s.ElapsedActive = 0, 0, 0
		s.EstimatedSession = 0
	}
	if !p.Enabled || s.Pending || s.RestUntil > 0 {
		return s
	}
	if p.SessionSeconds > 0 && s.SessionUsed >= Limits(p, s).Session {
		s.Pending = true
	}
	if s.Pending || exhausted(p, s) {
		s.Deadline, s.Frozen = 0, false
	}
	return s
}

// Reason returns the longer restriction. A simultaneous pending break still
// needs Confirm even when the daily cap is the longer one.
func Reason(p Policy, s State, now int64) string {
	if !p.Enabled {
		return ""
	}
	s = Tick(p, s, now)
	until := s.RestUntil
	if s.Pending {
		until = now + p.RestSeconds
	}
	if exhausted(p, s) {
		t := time.Unix(now, 0).In(beijing)
		midnight := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, beijing)
		if until <= midnight.Unix() {
			return "daily"
		}
	}
	if until > now {
		return "rest"
	}
	if blocked, _ := Schedule(p, now); blocked {
		return "schedule"
	}
	return ""
}

func interrupted(s State) State {
	if !s.Gap {
		s.Gaps++
	}
	s.Gap, s.LastSample = true, 0
	return s
}

// Restart preserves any absolute deadlines and discards the old traffic baseline.
func Restart(p Policy, s State, now int64) State {
	if p.Enabled && s.LastSample > 0 {
		s = interrupted(s)
	}
	s.LastSample = 0
	return Tick(p, s, now)
}

// Sample receives a single byte delta summed over all matching addresses and apps.
// A positive first delta can start a countdown but cannot backfill usage.
func Sample(p Policy, s State, now, bytes int64, valid bool) State {
	return sample(p, s, now, SampleSeconds, bytes, valid, true)
}

// SampleInterval receives an aggregate delta observed over seconds consecutive
// seconds. A cumulative-counter caller uses it only when its previous snapshot
// is exactly that old, so a delayed poll still covers the whole interval.
// A first observation establishes a baseline without charging.
func SampleInterval(p Policy, s State, now, seconds, bytes int64, valid bool) State {
	if seconds < 1 || seconds > MaxSampleAge {
		return Sample(p, s, now, bytes, false)
	}
	if seconds == SampleSeconds {
		return Sample(p, s, now, bytes, valid)
	}
	return sample(p, s, now, seconds, bytes, valid, false)
}

func sample(p Policy, s State, now, window, bytes int64, valid, fixed bool) State {
	if s.Day != "" && now > 0 && date(now) < s.Day {
		// A queued sample from an earlier day must not be charged after a
		// midnight timer tick has already rolled the daily allowance, and it
		// must not roll Day backward.
		s.LastSample = 0
		return s
	}
	s = Tick(p, s, now)
	if blocked, _ := Schedule(p, now); blocked || !p.Enabled || s.Pending || s.RestUntil > 0 || exhausted(p, s) {
		s.LastSample = 0
		return s
	}
	// A repeated observation for the same second is a no-op even when it is
	// marked invalid. It must not turn a valid baseline into a gap.
	if s.LastSample > 0 && now == s.LastSample {
		return s
	}
	if !valid || bytes < 0 || now <= 0 {
		return interrupted(s)
	}
	step := window
	if fixed {
		step = now - s.LastSample
		if step == 0 {
			return s
		}
		if s.LastSample > 0 && (step < 0 || step > SampleSeconds) {
			s = interrupted(s)
			s.LastSample, s.Gap = now, false
			return s
		}
		if s.LastSample == 0 || date(s.LastSample) != date(now) {
			step = 0
		}
	} else {
		if s.LastSample > 0 && now-s.LastSample != window {
			s = interrupted(s)
			s.LastSample, s.Gap = now, false
			return s
		}
		if s.LastSample > 0 && date(s.LastSample) != date(now) {
			// A multi-second interval crossing midnight cannot be split
			// safely between days; treat it as a fresh baseline.
			s.LastSample, s.Gap = now, false
			return s
		}
		if s.LastSample == 0 {
			step = 0
		}
	}
	s.LastSample, s.Gap = now, false
	return applySample(p, s, now, step, window, bytes)
}

func applySample(p Policy, s State, now, step, window, bytes int64) State {
	if window < 1 {
		window = 1
	}
	if bytes == 0 || bytes/window < p.ThresholdBPS {
		return s
	}
	if p.SessionSeconds > 0 && p.Clock == ClockElapsed && s.Deadline == 0 {
		s.Deadline = now + Limits(p, s).Session - s.SessionUsed
	}
	return chargeMeasured(p, s, now, step)
}

func chargeMeasured(p Policy, s State, now, charge int64) State {
	if p.DailySeconds > 0 {
		charge = min(charge, Limits(p, s).Daily-s.Used)
	}
	if p.SessionSeconds > 0 && p.Clock == ClockTraffic {
		charge = min(charge, Limits(p, s).Session-s.SessionUsed)
		s.SessionUsed += charge
	}
	if charge > 0 {
		s.LastCharged = now
		if p.Clock == ClockElapsed && p.SessionSeconds > 0 {
			s.ElapsedActive += charge
		}
	}
	s.Used += charge
	return Tick(p, s, now)
}

// CreditGap settles only the uncharged seconds between two video samples.
// Reserve the current measured second first, then clip to both limits.
func CreditGap(p Policy, s State, now, missing int64) (State, int64) {
	if missing <= 0 || missing >= p.VideoGapSeconds || p.VideoApp == "" || !p.Enabled || p.Clock != ClockTraffic || s.Pending || s.RestUntil > 0 || s.LastCharged != now || s.LastSample != now || s.Day != date(now) {
		return s, 0
	}
	return creditEstimate(p, s, now, missing)
}

// SettleReport consumes a verified batch once, including its last second.
// Sample has advanced the clock with zero bytes for each candidate second.
func SettleReport(p Policy, s State, now, seconds int64) (State, int64) {
	if p.VideoApp != "" {
		return s, 0
	}
	return settleObserved(p, s, now, seconds)
}

// SettleSession is exclusive with both per-packet and video gap accounting.
// A confirmed application interval may include at most two earlier reports.
func SettleSession(p Policy, s State, now, seconds int64) (State, int64) {
	if seconds > 270 {
		return s, 0
	}
	return settleObserved(p, s, now, seconds)
}

func settleObserved(p Policy, s State, now, seconds int64) (State, int64) {
	if blocked, _ := Schedule(p, now); blocked || seconds <= 0 || seconds > 300 || !p.Enabled || p.Clock != ClockTraffic || s.Gap || s.Pending || s.RestUntil > 0 || s.LastSample != now || s.LastCharged >= now || s.Day != date(now) || exhausted(p, s) {
		return s, 0
	}
	next, n := creditEstimate(p, s, now, seconds)
	if n > 0 {
		next.LastCharged = now
	}
	return next, n
}

func creditEstimate(p Policy, s State, now, charge int64) (State, int64) {
	if p.DailySeconds > 0 {
		charge = min(charge, Limits(p, s).Daily-s.Used)
	}
	if p.SessionSeconds > 0 {
		charge = min(charge, Limits(p, s).Session-s.SessionUsed)
	}
	if charge <= 0 {
		return s, 0
	}
	s.Used += charge
	s.EstimatedToday += charge
	if p.SessionSeconds > 0 {
		s.SessionUsed += charge
		s.EstimatedSession += charge
	}
	return Tick(p, s, now), charge
}

// Rest requests an early break without extending a current restriction.
func Rest(p Policy, s State, now int64) State {
	s = Tick(p, s, now)
	if p.Enabled && p.SessionSeconds > 0 && !s.Pending && s.RestUntil == 0 && !exhausted(p, s) {
		s.Pending, s.Deadline, s.LastSample = true, 0, 0
	}
	return s
}

// Confirm starts the full break only after enforcement has been verified.
// Repeated confirmations cannot move the end of an active break.
func Confirm(p Policy, s State, now int64) State {
	s = Tick(p, s, now)
	if p.Enabled && s.Pending {
		s = endSessionBonus(s, now)
		s.Pending, s.RestUntil, s.LastSample = false, now+p.RestSeconds, 0
	}
	return s
}

// EndRest ends only the confirmed break shown to the operator. A stale
// confirmation cannot release a later break or reset the daily counter.
func EndRest(p Policy, s State, expected, now int64) (State, error) {
	current := Tick(p, s, now)
	if !p.Enabled || current.Pending || expected <= now || current.RestUntil != expected {
		return s, errors.New("本次休息已结束或发生变化，请刷新配额")
	}
	current.RestUntil, current.SessionUsed, current.Deadline, current.LastSample = 0, 0, 0, 0
	current.Frozen = false
	current.ElapsedActive = 0
	current.EstimatedSession = 0
	return current, nil
}

// Reconfigure preserves consumed time. Only an explicitly disabled policy
// freezes a running countdown; network silence and process restarts do not.
func Reconfigure(old, next Policy, s State, now int64) State {
	s = Tick(old, s, now)
	s = retainProgress(s, old, next)
	running := s.Deadline > 0 || s.Frozen
	if old.Enabled != next.Enabled || !slices.Equal(old.Clients, next.Clients) || !slices.Equal(old.Apps, next.Apps) {
		s.LastSample = 0
	}
	if old.Clock != next.Clock && !s.Pending && s.RestUntil == 0 {
		if old.Clock == ClockElapsed && next.Clock == ClockTraffic {
			s.SessionUsed = s.ElapsedActive
			s.ElapsedActive = 0
		} else if old.Clock == ClockTraffic && next.Clock == ClockElapsed {
			s.ElapsedActive = s.SessionUsed
		}
	}
	s.Deadline, s.Frozen = 0, false
	if next.SessionSeconds == 0 {
		s = endSessionBonus(s, now)
		s.EstimatedSession = 0
		s.ElapsedActive = 0
		s.SessionUsed, s.RestUntil, s.Pending = 0, 0, false
	} else if running && next.Clock == ClockElapsed && !s.Pending && s.RestUntil == 0 {
		if next.Enabled {
			s.Deadline = now + max(0, Limits(next, s).Session-s.SessionUsed)
		} else {
			s.Frozen = true
		}
	}
	return Tick(next, s, now)
}
