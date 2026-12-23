package main

import "lansteward/internal/quota"

// Small background packets can satisfy a deliberately low traffic threshold.
// They cannot open or confirm a video interval. A strong single-second burst
// is immediate evidence; throttled loading can instead accumulate a short
// sliding window (Requet/ViCrypt-style stream features) with a meaningful peak.
const (
	videoBurstBytes      int64 = 64 * 1024
	videoBurstPeakBytes  int64 = 32 * 1024
	videoBurstTotalBytes int64 = 128 * 1024
	videoBurstWindow           = 5
)

func videoPayload(p quota.Policy, o observed) int64 {
	var n int64
	for _, client := range p.Clients {
		value := o.payload[appKey{client, p.VideoApp}]
		n += value.connection + value.dns
	}
	return n
}

func shiftVideoWindow(prev activity, now, bytes int64) [videoBurstWindow]int64 {
	var window [videoBurstWindow]int64
	if prev.videoAt > 0 && prev.videoAt+1 == now {
		window = prev.videoWindow
		copy(window[:], window[1:])
	}
	window[videoBurstWindow-1] = bytes
	return window
}

func burstEvidence(p quota.Policy, current int64, window [videoBurstWindow]int64) bool {
	if current >= max(videoBurstBytes, p.ThresholdBPS) {
		return true
	}
	if current <= 0 {
		return false
	}
	var total, peak int64
	for _, value := range window {
		total += value
		peak = max(peak, value)
	}
	return peak >= max(videoBurstPeakBytes, p.ThresholdBPS) && total >= videoBurstTotalBytes
}

// Settlement is retrospective. The anchor lives only in the policy's
// current activity record, never on disk. Each pending second was validated
// and left unbilled by the regular meter, including all concurrent apps.
// sameBeijingDay compares sample timestamps because Tick may have already
// advanced State.Day at midnight before the midnight sample is processed.
func sameBeijingDay(a, b int64) bool {
	return a > 0 && b > 0 && (a+8*3600)/86400 == (b+8*3600)/86400
}

func settlePlayback(item allowance, before quota.State, prev, live activity, now int64, o observed) (allowance, activity) {
	p, s := item.Policy, item.State
	if now == prev.end {
		return item, live
	}
	if now < prev.end {
		live.anchor, live.PendingSeconds = 0, 0
		return item, live
	}
	crossed := before.LastSample > 0 && !sameBeijingDay(before.LastSample, now)
	if crossed {
		live.anchor, live.PendingSeconds = 0, 0
		live.LastEstimate, live.LastEstimateAt = 0, 0
		return item, live
	}
	if before.Day == s.Day {
		live.LastEstimate, live.LastEstimateAt = prev.LastEstimate, prev.LastEstimateAt
	}
	// The first positive second after policy creation, restart or a gap is a
	// baseline for the regular meter (it cannot backfill usage), but it is
	// still valid evidence that a video interval started. Anchor it so a
	// following cached-playback pause can be estimated.
	if before.LastSample == 0 && s.LastSample == now && (before.Day == "" || before.Day == s.Day) &&
		!item.Conflict && !s.Pending && s.RestUntil == 0 && p.Enabled && quota.Reason(p, s, now) == "" {
		current := videoPayload(p, o)
		live.videoAt = now
		live.videoWindow = shiftVideoWindow(activity{}, now, current)
		if burstEvidence(p, current, live.videoWindow) {
			live.anchor = now
		}
		return item, live
	}
	if live.At != now || s.Gap || item.Conflict || before.Day != s.Day || !o.valid || !p.Enabled || s.Pending || s.RestUntil > 0 || quota.Reason(p, s, now) != "" {
		return item, live
	}
	current := videoPayload(p, o)
	live.videoAt = now
	live.videoWindow = shiftVideoWindow(prev, now, current)
	span := now - prev.anchor
	continuous := prev.anchor > 0 && span > 0 && span <= p.VideoGapSeconds && prev.end+1 == now && before.LastSample+1 == now && !before.Gap && before.RestUntil == 0 && !before.Pending
	charged := s.LastCharged == now && before.LastCharged != now
	if charged && burstEvidence(p, current, live.videoWindow) {
		if continuous && prev.PendingSeconds > 0 {
			state, extra := quota.CreditGap(p, s, now, prev.PendingSeconds)
			if extra > 0 {
				item.State = state
				live.LastEstimate, live.LastEstimateAt = extra, now
				live.History = markEstimates(live.History, span, extra)
			}
		}
		if quota.Reason(p, item.State, now) == "" {
			live.anchor = now
		}
	} else if continuous && span < p.VideoGapSeconds {
		live.anchor = prev.anchor
		live.PendingSeconds = prev.PendingSeconds
		if !charged {
			live.PendingSeconds++
		}
	}
	return item, live
}

func markEstimates(history string, span, n int64) string {
	marks := []byte(history)
	for i := len(marks) - 2; i >= 0 && i >= len(marks)-int(span) && n > 0; i-- {
		if marks[i] == '0' || marks[i] == 'b' {
			marks[i] = 'e'
			n--
		}
	}
	return string(marks)
}
