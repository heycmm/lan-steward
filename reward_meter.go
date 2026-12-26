package main

import (
	"fmt"
	"slices"

	"lansteward/internal/quota"
	"lansteward/internal/session"
	"lansteward/internal/usage"
)

// Attribution uses the same samples and the same settlement window as the
// active meter. It never reads the display's top-three list or trial totals.
func earning(item allowance, before quota.State, at int64) bool {
	p, s := item.Policy, item.State
	return p.Plan != nil && len(p.Plan.Rules) > 0 && !item.Conflict && s.LastCharged == at && s.Used > before.Used && !s.Gap
}

func earnTraffic(item allowance, before quota.State, o observed, at, window int64) allowance {
	if !earning(item, before, at) || !o.valid {
		return item
	}
	p := item.Policy
	evidence := make(map[string]int64)
	for _, rule := range p.Plan.Rules {
		var bytes int64
		for _, client := range p.Clients {
			c := o.payload[appKey{client, rule.App}]
			bytes += c.connection + c.dns
		}
		if bytes/window >= max(1, p.ThresholdBPS) {
			evidence[rule.App] = window
			if rule.App == p.VideoApp {
				evidence[rule.App] += item.State.EstimatedToday - before.EstimatedToday
			}
		}
	}
	item.State = quota.Earn(p, before, item.State, at, window, evidence)
	return item
}

func earnReport(item allowance, before quota.State, d usage.Delta, w reportWindow, at, all, confirmed int64) allowance {
	if !earning(item, before, at) {
		return item
	}
	evidence := make(map[string]int64)
	for _, c := range d.Matched {
		if c.PreviouslyMatched {
			evidence[c.Name] += c.Bytes
		}
	}
	for name, n := range evidence {
		evidence[name] = w.estimate(n, all, item.Policy.ThresholdBPS)
	}
	item.State = quota.Earn(item.Policy, before, item.State, at, confirmed, evidence)
	return item
}

// Keep the pre-settlement history for one confirming report. Replaying the
// pure session step with just one app's IDs prevents a simultaneous unrelated
// hit from satisfying that app's goal or bridging its unconfirmed silence.
type confirmation struct {
	prior   *session.History
	hits    []int64
	seconds int64
}

func (r sessionRun) earn(item allowance, before quota.State, at int64, ids map[string][]int64) (allowance, error) {
	if !earning(item, before, at) || r.confirmed == nil || r.view.LastReportAt != at {
		return item, nil
	}
	evidence := make(map[string]int64)
	for _, rule := range item.Policy.Plan.Rules {
		if !rule.Enabled {
			continue
		}
		if _, ok := evidence[rule.App]; ok {
			continue
		}
		var hits []int64
		for _, id := range ids[rule.App] {
			if slices.Contains(r.confirmed.hits, id) {
				hits = append(hits, id)
			}
		}
		if len(hits) == 0 {
			continue
		}
		_, n, err := session.Step(*r.confirmed.prior, r.confirmed.seconds, hits)
		if err != nil {
			return item, fmt.Errorf("confirmed reward interval: %w", err)
		}
		evidence[rule.App] = n
	}
	item.State = quota.Earn(item.Policy, before, item.State, at, r.view.LastAdded, evidence)
	return item, nil
}
