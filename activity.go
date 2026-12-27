package main

import (
	"cmp"
	"slices"
	"strings"

	"lansteward/internal/quota"
)

const historySeconds = 60

type contribution struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	Source string `json:"source"`
}

// One policy owns one shared second, even with concurrent apps or addresses.
// These transient details never enter the persisted quota checkpoint.
type activity struct {
	PendingSeconds int64 `json:"pending_seconds"`
	LastEstimate   int64 `json:"last_estimate"`
	LastEstimateAt int64 `json:"last_estimate_at"`
	anchor         int64
	At             int64          `json:"at"`
	Bytes          int64          `json:"bytes"`
	Apps           []contribution `json:"apps"`
	History        string         `json:"history"`
	LastAt         int64          `json:"last_at"`
	LastApps       []string       `json:"last_apps"`
	end            int64
	videoWindow    [videoBurstWindow]int64
	videoAt        int64
	rates          *rateHistory
}

type counts struct {
	dns        int64
	connection int64
}

func summarize(p quota.Policy, o observed) (int64, []contribution) {
	var total int64
	var top []contribution
	for _, name := range p.Apps {
		var all counts
		for _, client := range p.Clients {
			c := o.payload[appKey{client, name}]
			all.dns += c.dns
			all.connection += c.connection
		}
		size := all.dns + all.connection
		if size == 0 {
			continue
		}
		source := "both"
		if all.dns == 0 {
			source = "connection"
		} else if all.connection == 0 {
			source = "dns"
		}
		total += size
		top = append(top, contribution{Name: name, Bytes: size, Source: source})
	}
	slices.SortFunc(top, func(a, b contribution) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Name, b.Name))
	})
	return total, slices.Clone(top[:min(len(top), 3)])
}

func appendActivity(prev activity, at int64, mark byte) string {
	if prev.end == 0 || at-prev.end >= historySeconds || len(prev.History) != historySeconds {
		return strings.Repeat("-", historySeconds-1) + string(mark)
	}
	step := int(at - prev.end)
	return prev.History[step:] + strings.Repeat("-", step-1) + string(mark)
}

func recordActivity(prev activity, before quota.State, item allowance, at, total int64, apps []contribution) activity {
	if at == prev.end {
		return prev
	}
	if at < prev.end {
		// A backward clock step must not freeze the activity timeline until
		// the wall clock catches up to the old timestamp.
		prev = activity{}
	}
	out := activity{end: at, Apps: []contribution{}, LastAt: prev.LastAt, LastApps: prev.LastApps}
	if out.LastApps == nil {
		out.LastApps = []string{}
	}
	state := item.State
	mark := byte('-')
	charged := state.LastCharged == at && state.LastCharged != before.LastCharged
	valid := before.LastSample == at-quota.SampleSeconds && before.Day == state.Day && !before.Gap && !state.Gap && !item.Conflict
	if charged || (valid && state.LastSample == at && !state.Pending && state.RestUntil == 0) {
		out.At, out.Bytes = at, total
		if len(apps) > 0 {
			out.Apps = apps
		}
		switch {
		case charged:
			mark = '1'
			out.LastAt = at
			out.LastApps = make([]string, 0, len(apps))
			for _, a := range apps {
				out.LastApps = append(out.LastApps, a.Name)
			}
		case total > 0:
			mark = 'b'
		default:
			mark = '0'
		}
	}
	out.History = appendActivity(prev, at, mark)
	return out
}
