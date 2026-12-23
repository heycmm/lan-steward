package main

import (
	"math"
	"strings"

	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

// Only consecutive, per-device observations belong to one application report.
// These counters never survive a restart, policy edit or address change.
type reportWindow struct {
	Seconds int64
	Active  int64
	Bytes   int64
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
	all, delta := d.AllBytes, d.DeviceBytes
	if !d.Complete || delta > math.MaxInt64-w.Bytes || w.Seconds >= view.ReportWindowSeconds {
		if !item.State.Gap {
			item.State.Gaps++
		}
		item.State.Gap = true
		view.BatchStatus = "计数器变化或上报超时，已丢弃未确认时段"
		return item, recordActivity(prev, before, item, now, 0, nil), reportWindow{}, view
	}
	w.Seconds++
	w.Bytes += delta
	if delta >= max(1, p.ThresholdBPS) {
		w.Active++
	}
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
	item.State, view.LastBatchSeconds = quota.SettleReport(p, item.State, now, seconds)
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
