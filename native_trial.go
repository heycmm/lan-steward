package main

import (
	"maps"
	"math"
	"math/bits"

	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

// Only aggregates leave the in-memory trial. No path from this view to
// quota settlement, deadlines, or the iKuai rule switch.
type trialView struct {
	Since          int64  `json:"since"`
	Charged        int64  `json:"charged_seconds"`
	Estimated      int64  `json:"estimated_seconds"`
	Buffered       int64  `json:"buffered_seconds"`
	Pending        int64  `json:"pending_seconds"`
	Periodic       int64  `json:"periodic_events"`
	Batches        int64  `json:"batches"`
	Observed       int64  `json:"observed_seconds"`
	Missing        int64  `json:"missing_seconds"`
	ReportInterval int64  `json:"report_interval_seconds"`
	Cutoff         int64  `json:"cutoff_seconds"`
	Learned        bool   `json:"learned"`
	Buffer         int64  `json:"buffer_seconds"`
	Rate           int64  `json:"bytes_per_second"`
	RateSamples    int    `json:"rate_samples"`
	Votes          int    `json:"votes"`
	Trees          int    `json:"trees"`
	Status         string `json:"status"`
}

type trialPulse struct{ at, bytes int64 }

type trialApp struct {
	last   [4]trialPulse
	window [30]trialPulse
}

// Require four similar small transfers and three matching intervals.
// A single large transfer breaks the chain even if it is on the same cadence.
func (a trialApp) periodic() bool {
	period := a.last[0].at - a.last[1].at
	if period < 4 || period > 120 || a.last[3].at == 0 {
		return false
	}
	for i, p := range a.last {
		if p.bytes > 4096 || math.Abs(float64(p.bytes-a.last[0].bytes)) > float64(a.last[0].bytes)/4 {
			return false
		}
		if i > 0 && math.Abs(float64(a.last[i-1].at-p.at-period)) > 1 {
			return false
		}
	}
	return true
}

func (a trialApp) features(now, n, all int64) (trialFeatures, [videoBurstWindow]int64) {
	x := trialFeatures{bytes: n, share: int64(100 * float64(n) / float64(all))}
	var window [videoBurstWindow]int64
	for _, p := range a.window {
		age := now - p.at
		if p.at == 0 || age >= 30 {
			continue
		}
		x.hits30++
		if age < 10 {
			x.hits10++
		}
		if age < 5 {
			x.hits5++
			x.peak = max(x.peak, p.bytes)
			window[videoBurstWindow-1-age] = p.bytes
		}
	}
	return x, window
}

type trialRun struct {
	view    trialView
	apps    map[int64]*trialApp
	video   trialVideo
	videoID int64
	batch   reportWindow
	// One entry for every possible second in the maximum playback gap.
	// Overlapping applications and retrospective confirmations share it.
	confirmed [181]int64
}

func (r trialRun) interrupted(reason string) trialRun {
	v := r.view
	v.Pending, v.Buffer, v.Cutoff, v.Rate, v.RateSamples = 0, 0, 0, 0, 0
	v.Learned, v.Votes, v.ReportInterval = false, 0, 0
	v.Status = reason
	return trialRun{view: v}
}

// The receiver is a private copy of the proposed transition.
func (r *trialRun) confirm(at int64) {
	i := at % int64(len(r.confirmed))
	if r.confirmed[i] != at {
		r.confirmed[i] = at
		r.view.Estimated++
	}
}

func (r *trialRun) pending(now int64) int64 {
	var mask uint32
	for _, a := range r.apps {
		for _, p := range a.window {
			if p.at > 0 && now-p.at < 30 && r.confirmed[p.at%int64(len(r.confirmed))] != p.at {
				mask |= 1 << (now - p.at)
			}
		}
	}
	return int64(bits.OnesCount32(mask))
}

func (r *trialRun) observeApp(p quota.Policy, c usage.Change, all, now int64) bool {
	var a trialApp
	if old := r.apps[c.ID]; old != nil {
		a = *old
	}
	r.apps[c.ID] = &a
	copy(a.last[1:], a.last[:])
	a.last[0] = trialPulse{now, c.Bytes}
	if a.periodic() {
		r.view.Periodic++
		a.window = [30]trialPulse{}
		return false
	}
	a.window[now%30] = a.last[0]
	x, window := a.features(now, c.Bytes, all)
	votes := foregroundForest.votes(x)
	r.view.Votes = max(r.view.Votes, votes)
	strong := c.Bytes >= videoBurstPeakBytes && burstEvidence(p, c.Bytes, window)
	sustained := x.hits5 >= 2 || x.hits10 >= 3 || x.hits30 >= 5
	if strong {
		r.confirm(now)
	}
	if sustained && votes > len(foregroundForest)/2 {
		for _, pulse := range a.window {
			if pulse.at > 0 && now-pulse.at < 30 {
				r.confirm(pulse.at)
			}
		}
	}
	return strong
}

func (r *trialRun) observeVideo(c usage.Change, now, limit int64) {
	if c.ID > 0 {
		if r.videoID != c.ID {
			r.video, r.videoID = trialVideo{}, c.ID
		}
		var extra int64
		anchor := r.video.last
		r.video, extra = r.video.burst(now, c.Bytes, limit)
		before := r.view.Estimated
		for i := int64(1); i <= extra; i++ {
			r.confirm(anchor + i)
		}
		r.view.Buffered += r.view.Estimated - before
	}
	v := r.video
	r.view.Cutoff, r.view.Learned = v.cutoff, v.learned
	r.view.Rate, r.view.RateSamples = v.rate(), v.samples
	r.view.Buffer = max(0, v.buffer-(now-v.last))
}

// Keep a bounded, copy-on-write profile set. On capacity pressure reject
// the whole frame instead of selecting applications in map iteration order.
func (r trialRun) direct(p quota.Policy, d usage.Delta, at int64) trialRun {
	original := r.view
	r.view.Status = "按秒对照中"
	if len(d.Matched) > 0 {
		r.apps = maps.Clone(r.apps)
		if r.apps == nil {
			r.apps = make(map[int64]*trialApp)
		}
		if len(r.apps)+len(d.Matched) > 64 {
			maps.DeleteFunc(r.apps, func(_ int64, a *trialApp) bool { return at-a.last[0].at > 120 })
		}
		r.view.Votes = 0
	}
	var video usage.Change
	strong := 0
	for _, c := range d.Matched {
		if !c.PreviouslyMatched || c.Bytes < max(1, p.ThresholdBPS) {
			continue
		}
		if r.apps[c.ID] == nil && len(r.apps) >= 64 {
			r.view = original
			r.view.Observed--
			r.view.Missing++
			return r.interrupted("活跃应用过多，已中断对照")
		}
		if r.observeApp(p, c, max(d.AllBytes, d.DeviceBytes), at) && c.Name == p.VideoApp {
			strong++
			video = c
		}
	}
	if !d.VideoPresent || strong > 1 {
		r.video, r.videoID = trialVideo{}, 0
		r.view.Buffer, r.view.Cutoff, r.view.Rate, r.view.RateSamples, r.view.Learned = 0, 0, 0, 0, false
	} else if p.VideoApp != "" {
		r.observeVideo(video, at, p.VideoGapSeconds)
	}
	r.view.Pending = r.pending(at)
	return r
}

func (r trialRun) observe(p quota.Policy, d usage.Delta, at, last, charged, reportSeconds int64) trialRun {
	if !sameBeijingDay(r.view.Since, at) {
		r = trialRun{view: trialView{Since: at, Trees: len(foregroundForest)}}
	}
	r.view.Charged += charged
	if last == 0 || !sameBeijingDay(last, at) {
		return r.interrupted("正在建立对照基线")
	}
	if at != last+1 || !d.SameSession || !d.DeviceContinuous || !d.Complete || d.Overflow {
		r.view.Missing += max(1, at-last)
		return r.interrupted("采样不连续或计数器异常，已清除候选")
	}
	r.view.Observed++
	w := r.batch
	if w.Bytes > math.MaxInt64-d.DeviceBytes || reportSeconds > 0 && w.Seconds >= reportSeconds {
		r.view.Observed -= w.Seconds + 1
		r.view.Missing += w.Seconds + 1
		return r.interrupted("上报超时或计数器溢出，已清除候选")
	}
	w.Seconds++
	w.Bytes += d.DeviceBytes
	if d.DeviceBytes >= max(1, p.ThresholdBPS) {
		w.Active++
	}
	if d.AllBytes == 0 {
		r.batch = w
		if reportSeconds > 0 {
			r.view.Status, r.view.Pending = "等待爱快批量上报", w.Active
			return r
		}
		return r.direct(p, d, at)
	}
	var matched int64
	for _, c := range d.Matched {
		if c.PreviouslyMatched {
			matched += c.Bytes
		}
	}
	// A delayed counter dump does not describe a burst at this instant.
	// Besides explicit reports and app deltas above twice the device delta,
	// iKuai can withhold a small application delta while device traffic runs
	// for a full minute. Treat that censored report as a batch only when the
	// device was active across multiple seconds and the reported app bytes
	// are far below the device total; ordinary video bursts keep their
	// per-second and cache evidence.
	delayed := w.Seconds > 1 && w.Active > 1 && w.Bytes > 2*d.AllBytes &&
		matched >= max(int64(sessionMinPeak), p.ThresholdBPS)
	if reportSeconds > 0 || d.DeviceBytes < d.AllBytes-d.DeviceBytes || delayed {
		if reportSeconds == 0 && w.Seconds > sessionMaxWindow {
			r.view.Observed -= w.Seconds
			r.view.Missing += w.Seconds
			return r.interrupted("应用延迟上报超过 90 秒，未作估算")
		}
		r = r.interrupted("本批按设备活跃时间与应用流量占比估算")
		r.view.Estimated += w.estimate(matched, d.AllBytes, p.ThresholdBPS)
		r.view.Batches++
		r.view.ReportInterval = w.Seconds
		return r
	}
	r.view.ReportInterval = w.Seconds
	r.batch = reportWindow{}
	return r.direct(p, d, at)
}
