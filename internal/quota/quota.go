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
	ClockElapsed = "elapsed"
	ClockTraffic = "traffic"
	interval     = 5
	maxStep      = interval * 3 / 2
	daySeconds   = 24 * 60 * 60
)

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

type Policy struct {
	ID             string   `json:"id"`
	Clients        []string `json:"clients"`
	Apps           []string `json:"apps"`
	DailySeconds   int64    `json:"daily_seconds"`
	SessionSeconds int64    `json:"session_seconds"`
	RestSeconds    int64    `json:"rest_seconds"`
	Clock          string   `json:"clock"`
	ThresholdBPS   int64    `json:"threshold_bps"`
	Enabled        bool     `json:"enabled"`
}

type State struct {
	Used        int64  `json:"used"`
	SessionUsed int64  `json:"session_used"`
	Deadline    int64  `json:"deadline"`
	RestUntil   int64  `json:"rest_until"`
	Gaps        int64  `json:"gaps"`
	LastSample  int64  `json:"last_sample"`
	Day         string `json:"day"`
	Pending     bool   `json:"pending"`
	Frozen      bool   `json:"frozen"`
	Gap         bool   `json:"gap"`
}

func Validate(p Policy) error {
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
	case p.DailySeconds < 0 || p.DailySeconds > daySeconds || p.SessionSeconds < 0 || p.SessionSeconds > daySeconds || p.RestSeconds < 0 || p.RestSeconds > daySeconds:
		return errors.New("每日、分段和休息时长均应为 0 到 86400 秒")
	case p.DailySeconds == 0 && p.SessionSeconds == 0:
		return errors.New("请设置每日上限或单次使用时长")
	case (p.SessionSeconds == 0) != (p.RestSeconds == 0):
		return errors.New("单次使用时长和休息时长必须同时设置")
	case p.DailySeconds > 0 && p.SessionSeconds > p.DailySeconds:
		return errors.New("单次使用时长不可超过每日上限")
	case p.Clock != ClockElapsed && p.Clock != ClockTraffic && (p.Clock != "" || p.SessionSeconds > 0):
		return errors.New("请选择首次命中倒计时或累计活跃流量")
	case p.ThresholdBPS < 0 || p.ThresholdBPS > 1_000_000_000:
		return errors.New("活跃阈值应为 0 到 1000000000 字节每秒")
	}
	return nil
}

func exhausted(p Policy, s State) bool {
	return p.DailySeconds > 0 && s.Used >= p.DailySeconds
}

func date(now int64) string {
	return time.Unix(now, 0).In(beijing).Format(time.DateOnly)
}

// Tick advances wall-clock deadlines without manufacturing a traffic sample.
// A backward clock correction must not grant a fresh daily allowance.
func Tick(p Policy, s State, now int64) State {
	if today := date(now); s.Day == "" {
		s.Day = today
	} else if today > s.Day {
		if exhausted(p, s) && !s.Pending && s.RestUntil == 0 {
			s.SessionUsed, s.Deadline, s.Frozen = 0, 0, false
		}
		s.Day, s.Used = today, 0
	}
	if s.RestUntil > 0 && now >= s.RestUntil {
		s.RestUntil, s.SessionUsed = 0, 0
	}
	if !p.Enabled || s.Pending || s.RestUntil > 0 {
		return s
	}
	if s.Deadline > 0 {
		s.SessionUsed = max(s.SessionUsed, p.SessionSeconds-max(0, s.Deadline-now))
	}
	if p.SessionSeconds > 0 && s.SessionUsed >= p.SessionSeconds {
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
// A fresh positive five-second delta can start a countdown but cannot backfill usage.
func Sample(p Policy, s State, now, bytes int64, valid bool) State {
	s = Tick(p, s, now)
	if !p.Enabled || s.Pending || s.RestUntil > 0 || exhausted(p, s) {
		s.LastSample = 0
		return s
	}
	if !valid || bytes < 0 || now <= 0 {
		return interrupted(s)
	}
	step := now - s.LastSample
	if step == 0 {
		return s
	}
	if s.LastSample > 0 && (step < 0 || step > maxStep) {
		s = interrupted(s)
		s.LastSample, s.Gap = now, false
		return s
	}
	if s.LastSample == 0 || date(s.LastSample) != date(now) {
		step = 0
	}
	s.LastSample, s.Gap = now, false
	window := step
	if window == 0 {
		window = interval
	}
	if bytes == 0 || bytes/window < p.ThresholdBPS {
		return s
	}

	if p.SessionSeconds > 0 && p.Clock == ClockElapsed && s.Deadline == 0 {
		s.Deadline = now + p.SessionSeconds - s.SessionUsed
	}
	charge := step
	if p.DailySeconds > 0 {
		charge = min(charge, p.DailySeconds-s.Used)
	}
	if p.SessionSeconds > 0 && p.Clock == ClockTraffic {
		charge = min(charge, p.SessionSeconds-s.SessionUsed)
		s.SessionUsed += charge
	}
	s.Used += charge
	return Tick(p, s, now)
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
		s.Pending, s.RestUntil, s.LastSample = false, now+p.RestSeconds, 0
	}
	return s
}

// Reconfigure preserves consumed time. Only an explicitly disabled policy
// freezes a running countdown; network silence and process restarts do not.
func Reconfigure(old, next Policy, s State, now int64) State {
	s = Tick(old, s, now)
	running := s.Deadline > 0 || s.Frozen
	if old.Enabled != next.Enabled || !slices.Equal(old.Clients, next.Clients) || !slices.Equal(old.Apps, next.Apps) {
		s.LastSample = 0
	}
	s.Deadline, s.Frozen = 0, false
	if next.SessionSeconds == 0 {
		s.SessionUsed, s.RestUntil, s.Pending = 0, 0, false
	} else if running && next.Clock == ClockElapsed && !s.Pending && s.RestUntil == 0 {
		if next.Enabled {
			s.Deadline = now + max(0, next.SessionSeconds-s.SessionUsed)
		} else {
			s.Frozen = true
		}
	}
	return Tick(next, s, now)
}
