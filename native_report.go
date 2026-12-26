package main

import (
	"math"
	"strings"

	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

const smallTransferBytes = 4 << 10

type appReport struct {
	peak, deferred int64
}

// A tiny update outside the selected scope can arrive between two dumps
// of a busy device's application counters. Keep its bytes in the denominator
// without closing the report. Never defer a possible match or a quiet poll
// with a late application dump.
func (r appReport) observe(d usage.Delta, threshold int64) (appReport, int64, bool) {
	previous := r.peak
	r.peak = max(r.peak, d.DeviceBytes)
	if d.AllBytes == 0 {
		return r, 0, true
	}
	peak := max(int64(sessionMinPeak), threshold)
	if previous >= peak && d.DeviceBytes >= peak && len(d.Matched) == 0 && d.AllBytes <= smallTransferBytes-r.deferred {
		r.deferred += d.AllBytes
		return r, 0, true
	}
	if d.AllBytes > math.MaxInt64-r.deferred {
		return appReport{}, 0, false
	}
	return r, d.AllBytes + r.deferred, true
}

// Only consecutive, per-device observations belong to one application report.
// These counters never survive a restart, policy edit or address change.
type reportWindow struct {
	Seconds int64
	Active  int64
	Bytes   int64
	report  appReport
}

func (w reportWindow) observe(d usage.Delta, threshold int64) (reportWindow, int64, bool) {
	report, all, ok := w.report.observe(d, threshold)
	if !ok || d.DeviceBytes > math.MaxInt64-w.Bytes {
		return w, 0, false
	}
	w.report = report
	w.Seconds++
	w.Bytes += d.DeviceBytes
	if d.DeviceBytes >= max(1, threshold) {
		w.Active++
	}
	return w, all, true
}

type batchStatus struct {
	ReportWindowSeconds int64  `json:"report_window_seconds,omitempty"`
	CandidateSeconds    int64  `json:"candidate_seconds"`
	LastBatchAt         int64  `json:"last_batch_at"`
	LastBatchSeconds    int64  `json:"last_batch_seconds"`
	BatchStatus         string `json:"batch_status,omitempty"`
}

// Bytes cannot establish foreground time. Estimate only the matched share
// of reported application bytes across active seconds. Device bytes gate
// activity, but must not dilute the share: iKuai can leave long-lived
// application counters unchanged for a minute while device counters grow.
func (w reportWindow) estimate(matched, all, threshold int64) int64 {
	if w.Active == 0 || matched <= 0 || all <= 0 || matched > all {
		return 0
	}
	weight := float64(matched) / float64(all)
	return min(w.Active, int64(math.Round(float64(w.Active)*weight)), matched/max(1, threshold))
}

func reportSample(item allowance, d usage.Delta, now int64, prev activity, w reportWindow, view batchStatus) (allowance, activity, reportWindow, batchStatus) {
	p, before := item.Policy, item.State
	if now == prev.end && now > 0 {
		return item, prev, w, view
	}
	valid := d.DeviceValid && d.Online && !item.Conflict
	item.State = quota.Sample(p, before, now, 0, valid)
	fresh := d.DeviceContinuous && before.LastSample == now-quota.SampleSeconds &&
		item.State.LastSample == now && (now+8*3600)%86400 != 0
	view.CandidateSeconds = 0
	if !fresh || !valid {
		view.BatchStatus = "正在建立计时基线"
		return item, recordActivity(prev, before, item, now, 0, nil), reportWindow{}, view
	}
	next, all, ok := w.observe(d, p.ThresholdBPS)
	if !d.Complete || !ok || w.Seconds >= view.ReportWindowSeconds {
		if !item.State.Gap {
			item.State.Gaps++
		}
		item.State.Gap = true
		view.BatchStatus = "计数器变化或上报超时，已丢弃未确认时段"
		return item, recordActivity(prev, before, item, now, 0, nil), reportWindow{}, view
	}
	w = next
	if all == 0 {
		view.BatchStatus = "等待爱快更新应用流量"
		view.CandidateSeconds = w.Active
		return item, recordActivity(prev, before, item, now, 0, nil), w, view
	}
	measured, o := nativePayload(p, d)
	matched, apps := summarize(measured, o)
	for i := range apps {
		apps[i].Source = "ikuai"
	}
	seconds := w.estimate(matched, all, p.ThresholdBPS)
	item.State, _ = quota.SettleReport(p, item.State, now, seconds)
	item = earnReport(item, before, d, w, now, all, seconds)
	view.LastBatchSeconds = max(0, item.State.Used-before.Used)
	view.LastBatchAt = now
	view.BatchStatus = "已按受管应用流量占比估算"
	if matched == 0 {
		view.BatchStatus = "本批未命中受管应用"
	}
	live := recordActivity(prev, before, item, now, matched, apps)
	if view.LastBatchSeconds > 0 {
		live.LastEstimate, live.LastEstimateAt = view.LastBatchSeconds, now
		// There is no evidence for assigning the charge to a specific second.
		live.History = strings.TrimSuffix(live.History, "1") + "e"
	}
	return item, live, reportWindow{}, view
}
