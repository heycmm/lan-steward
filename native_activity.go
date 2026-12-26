package main

import (
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

// Translate matched counter changes once for the local traffic and video
// estimators. The saved policy retains the original application selectors.
func nativePayload(p quota.Policy, d usage.Delta) (quota.Policy, observed) {
	o := observed{valid: !d.Overflow}
	p.Apps = nil
	if len(d.Matched) == 0 || d.Overflow {
		return p, o
	}
	o.payload = make(map[appKey]counts, len(d.Matched))
	p.Apps = make([]string, 0, len(d.Matched))
	for _, change := range d.Matched {
		k := appKey{p.Clients[0], change.Name}
		if _, found := o.payload[k]; !found {
			p.Apps = append(p.Apps, change.Name)
		}
		o.payload[k] = counts{connection: o.payload[k].connection + change.Bytes}
	}
	return p, o
}

// Translate one device's cumulative counters to the same single aggregate
// observation used by the gateway. Bind the per-device totals to one address,
// even if several addresses share this policy.
func nativeSample(item allowance, d usage.Delta, now int64, prev activity) (allowance, activity) {
	if now == prev.end && now > 0 {
		return item, prev
	}
	p := item.Policy
	valid := d.Online && len(p.Clients) > 0
	sameSession := valid && d.SameSession
	// The scheduler may have ticked the policy into the new Beijing day
	// before this sample. Never settle yesterday's pending playback today.
	if now > 0 && (now+8*60*60)%(24*60*60) == 0 {
		prev.anchor, prev.PendingSeconds = 0, 0
		prev.LastEstimate, prev.LastEstimateAt = 0, 0
	}
	elapsed := now - item.State.LastSample
	if sameSession && item.State.LastSample > 0 && elapsed == 0 {
		return item, prev
	}
	if !sameSession || item.State.LastSample == 0 || elapsed < 1 || elapsed > quota.MaxSampleAge {
		prev.anchor, prev.PendingSeconds = 0, 0
		if valid && !sameSession && item.State.LastSample > 0 {
			item.State = quota.Restart(p, item.State, now)
		}
		return samplePolicy(item, observed{valid: valid}, now, prev)
	}

	measured, o := nativePayload(p, d)
	item.Policy = measured
	// Only a comparable video row (including a stable zero delta) can bridge
	// buffered playback. A missing or reset counter breaks that evidence.
	if elapsed != quota.SampleSeconds || !d.VideoPresent {
		prev.anchor, prev.PendingSeconds, prev.videoAt = 0, 0, 0
	}
	next, live := samplePolicyWindow(item, o, now, elapsed, prev)
	next.Policy = p
	if now > prev.end {
		for i := range live.Apps {
			live.Apps[i].Source = "ikuai"
		}
	}
	return next, live
}
