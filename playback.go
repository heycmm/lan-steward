package main

import "lansteward/internal/quota"

// Small background packets can satisfy a deliberately low traffic threshold.
// They cannot open or confirm a video interval.
const videoBurstBytes int64 = 64 * 1024

func videoEvidence(p quota.Policy, o observed) bool {
	var n int64
	for _, client := range p.Clients {
		value := o.payload[appKey{client, p.VideoApp}]
		n += value.connection + value.dns
	}
	return n >= max(videoBurstBytes, p.ThresholdBPS)
}

// Settlement is retrospective. The anchor lives only in the policy's
// current activity record, never on disk. Each pending second was validated
// and left unbilled by the regular meter, including all concurrent apps.
func settlePlayback(item allowance, before quota.State, prev, live activity, now int64, o observed) (allowance, activity) {
	p, s := item.Policy, item.State
	if now <= prev.end {
		if now < prev.end || !o.valid || item.Conflict {
			live.anchor, live.PendingSeconds = 0, 0
		}
		return item, live
	}
	if before.Day == s.Day {
		live.LastEstimate, live.LastEstimateAt = prev.LastEstimate, prev.LastEstimateAt
	}
	if live.At != now || s.Gap || item.Conflict || before.Day != s.Day || !o.valid || !p.Enabled || s.Pending || s.RestUntil > 0 || quota.Reason(p, s, now) != "" {
		return item, live
	}
	span := now - prev.anchor
	continuous := prev.anchor > 0 && span > 0 && span <= p.VideoGapSeconds && prev.end+1 == now && before.LastSample+1 == now && !before.Gap && before.RestUntil == 0 && !before.Pending
	charged := s.LastCharged == now && before.LastCharged != now
	if charged && videoEvidence(p, o) {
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
