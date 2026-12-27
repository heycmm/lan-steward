package main

import (
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

// Oldest first, ending at End. A null entry is unobserved, never an idle
// second. Device rows contain [download, upload], local rows [matched bytes].
// Published rows and windows are immutable, even after releasing usage.mu.
type rateHistory struct {
	End     int64                   `json:"end"`
	Samples [historySeconds][]int64 `json:"samples"`
}

func (h *rateHistory) append(at int64, rate []int64) *rateHistory {
	if h != nil && at == h.End {
		return h
	}
	next := &rateHistory{End: at}
	if h != nil && at > h.End && at-h.End < historySeconds && sameBeijingDay(h.End, at) {
		copy(next.Samples[:], h.Samples[at-h.End:])
	}
	next.Samples[historySeconds-1] = rate
	return next
}

func (h *rateHistory) matched(sample, bytes, at int64) *rateHistory {
	if sample != at || bytes < 0 {
		return h.append(at, nil)
	}
	return h.append(at, []int64{bytes})
}

// Use the existing online-table counters, not the much slower application
// dumps. Do not retain addresses, application history or absolute totals in
// the API. Restriction switches can stop billing while the device is busy.
type deviceHistory struct {
	rates           *rateHistory
	since, down, up int64
}

func (d deviceHistory) observe(s usage.Snapshot, at int64) deviceHistory {
	if !s.Online || !s.DeviceValid || s.OnlineSince <= 0 {
		return deviceHistory{}
	}
	if d.since != s.OnlineSince || d.rates == nil || at < d.rates.End || !sameBeijingDay(d.rates.End, at) {
		d = deviceHistory{}
	} else if at == d.rates.End {
		return d
	}
	var rate []int64
	if d.rates != nil && at == d.rates.End+1 && s.DownloadBytes >= d.down && s.UploadBytes >= d.up {
		rate = []int64{s.DownloadBytes - d.down, s.UploadBytes - d.up}
	}
	return deviceHistory{rates: d.rates.append(at, rate), since: s.OnlineSince, down: s.DownloadBytes, up: s.UploadBytes}
}

// The home screen refreshes every five seconds. Allow two more seconds
// for delivery; a disconnected client must stop projecting.
const displayHorizon = 7

// This interval is never consumed by accounting, rewards or enforcement.
type projection struct {
	From  int64 `json:"from"`
	Until int64 `json:"until"`
}

func (v usageView) displayClock(now, hit int64) *projection {
	p, s := v.Policy, v.State
	if !p.Enabled || v.Conflict || v.Reason != "" || s.Pending || s.Frozen || s.Gap || s.RestUntil != 0 ||
		s.LastSample <= 0 || s.LastSample > now || now-s.LastSample > quota.MaxSampleAge {
		return nil
	}
	from, window := s.LastCharged, int64(displayHorizon)
	n := v.Native
	if n != nil && (!n.Ready || !n.Online || !n.Confirmed || n.Enabled || n.LastSample != s.LastSample) {
		return nil
	}
	switch {
	case p.Clock == quota.ClockTraffic && (n != nil && n.Session != nil && n.Session.Mode == sessionEnforce ||
		v.Session != nil && v.Session.Mode == sessionEnforce):
		from, window = hit, sessionMaxWindow
	case p.Clock == quota.ClockTraffic && n != nil && n.ReportWindowSeconds > 0:
		if n.LastBatchSeconds == 0 || n.LastBatchAt != s.LastCharged {
			return nil
		}
		from, window = n.LastBatchAt, n.ReportWindowSeconds
	case from != s.LastSample:
		return nil
	}
	if !sameBeijingDay(from, now) || from > s.LastSample || now-from >= window {
		return nil
	}
	until := min(from+window, now+displayHorizon, ((now+28800)/86400+1)*86400-28800)
	if v.TimePlan != nil && v.TimePlan.Boundary > 0 {
		until = min(until, v.TimePlan.Boundary)
	}
	limits := quota.Limits(p, s)
	if limits.Daily > 0 {
		until = min(until, from+limits.Daily-s.Used)
	}
	if p.Clock == quota.ClockTraffic && limits.Session > 0 {
		until = min(until, from+limits.Session-s.SessionUsed)
	}
	if s.Deadline > 0 {
		until = min(until, s.Deadline)
	}
	if until <= from {
		return nil
	}
	return &projection{From: from, Until: until}
}
