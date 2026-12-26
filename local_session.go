package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"strconv"

	"lansteward/internal/quota"
)

const localMinBytes int64 = 128 * 1024

type localPlan struct {
	connectionOnly bool
	sessionConfig
	window int64
}

func readLocalPlan() (localPlan, error) {
	p := localPlan{sessionConfig: sessionConfig{Mode: os.Getenv("STEWARD_LOCAL_SESSION"), MinBytes: localMinBytes}, window: 20}
	switch os.Getenv("STEWARD_CONNECTION_ONLY") {
	case "true":
		p.connectionOnly = true
	case "", "false":
	default:
		return localPlan{}, errors.New("STEWARD_CONNECTION_ONLY must be true or false")
	}
	if p.Mode == "" {
		p.Mode = "off"
	}
	if p.Mode != "off" {
		if err := p.sessionConfig.validate(); err != nil {
			return localPlan{}, fmt.Errorf("STEWARD_LOCAL_SESSION: %w", err)
		}
		if raw := os.Getenv("STEWARD_LOCAL_WINDOW_SECONDS"); raw != "" {
			seconds, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || seconds < 2 || seconds > 60 {
				return localPlan{}, errors.New("STEWARD_LOCAL_WINDOW_SECONDS must be 2 to 60")
			}
			p.window = seconds
		}
	}
	if (p.connectionOnly || p.Mode != "off") && (os.Getenv("STEWARD_INSPECT") != "ndpi" || os.Getenv("STEWARD_METER_PIPE") != "1") {
		return localPlan{}, errors.New("connection filtering and local sessions require a packet or ebpf meter and STEWARD_INSPECT=ndpi")
	}
	return p, nil
}

// Never silently combine two estimators. A configured video policy may be
// compared, but it keeps its existing billing clock until explicitly changed.
func (p localPlan) applies(policy quota.Policy) bool {
	return policy.Clock == quota.ClockTraffic && (p.Mode == sessionCompare || p.Mode == sessionEnforce && policy.VideoApp == "")
}

type localStatus struct {
	sessionView
	WindowSeconds int64 `json:"window_seconds"`
	PeakBytes     int64 `json:"peak_bytes"`
}

type burst struct{ total, peak int64 }

type localRun struct {
	sessionRun
	apps  map[int64]burst
	quiet int64
}

func (r localRun) reset(reason string) localRun {
	return localRun{sessionRun: r.interrupted(reason)}
}

func (r localRun) status(plan localPlan, p quota.Policy) *localStatus {
	if !plan.applies(p) {
		return nil
	}
	v := r.view
	v.sessionConfig = plan.sessionConfig
	return &localStatus{sessionView: v, WindowSeconds: plan.window, PeakBytes: sessionMinPeak}
}

// The policy owns the app order. Its stable one-based slots live only until
// the next policy edit, so an offline gateway needs no vendor application IDs.
// Only payload attributed to the individual connection supplies evidence.
func (r localRun) observeWindow(plan localPlan, p quota.Policy, o observed, at int64) (localRun, int64, error) {
	r.seconds++
	r.apps = maps.Clone(r.apps)
	for i, name := range p.Apps {
		var bytes int64
		for _, client := range p.Clients {
			bytes += o.payload[appKey{client, name}].connection
		}
		if bytes <= 0 {
			continue
		}
		if r.apps == nil {
			r.apps = make(map[int64]burst)
		}
		id := int64(i + 1)
		prev := r.apps[id]
		r.apps[id] = burst{total: min(plan.MinBytes, prev.total+min(plan.MinBytes, bytes)), peak: max(prev.peak, bytes)}
	}
	if r.seconds < plan.window {
		if r.view.CandidateSeconds == 0 {
			r.view.Status = "等待本地连接采样"
		}
		return r, 0, nil
	}
	windowSeconds := r.seconds
	var hits []int64
	for id, b := range r.apps {
		if b.total >= plan.MinBytes && b.peak >= max(int64(sessionMinPeak), p.ThresholdBPS) {
			hits = append(hits, id)
		}
	}
	r.apps, r.seconds = nil, 0
	if len(hits) == 0 {
		// Cache playback produces no packets. Hold quiet windows until the same
		// app produces another burst, then bridge them as one empty interval
		// (bounded by the C session engine's maximum interval) instead of
		// discarding the preceding active window after a single empty window.
		r.quiet += windowSeconds
		if r.quiet > sessionMaxWindow {
			r.sessionRun = r.interrupted("静默超过缓存窗口，已清除候选")
			r.quiet = 0
		} else {
			r.view.Status = "等待同一应用再次命中"
		}
		return r, 0, nil
	}
	if r.quiet > 0 {
		next, err := r.sessionRun.quietInterval(r.quiet)
		if err != nil {
			return localRun{sessionRun: next}, 0, err
		}
		r.sessionRun = next
		r.quiet = 0
	}
	r.sessionRun.seconds = windowSeconds
	next, added, err := r.sessionRun.confirmWindow(hits, at)
	return localRun{sessionRun: next}, added, err
}

func (r localRun) sample(plan localPlan, item allowance, o observed, at int64, prev activity) (allowance, activity, localRun, error) {
	p, before := item.Policy, item.State
	if at > 0 && (at == prev.end || at == before.LastSample) {
		// A repeated timestamp is a no-op even when the duplicate carries an
		// error; it must not clear a valid session window.
		return item, prev, r, nil
	}
	if r.view.Since > 0 && (at+28800)/86400 != (r.view.Since+28800)/86400 {
		r = localRun{}
	}
	r.sessionRun = r.start(plan.sessionConfig, at)
	bytes, apps := summarize(p, o)
	item = identifyOwner(item, o, bytes)
	valid := o.valid && !item.Conflict
	open := p.Enabled && quota.Reason(p, before, at) == ""
	var added int64
	var err error
	if !open || !valid || before.LastSample <= 0 || before.LastSample+1 != at || before.Gap || (at+28800)%86400 == 0 || before.RestUntil > 0 {
		r = r.reset("等待连续有效采样")
	} else {
		r, added, err = r.observeWindow(plan, p, o, at)
	}
	var live activity
	if plan.Mode == sessionCompare {
		item, live = billActivity(item, o, at, prev, bytes, apps)
	} else {
		item.State = quota.Sample(p, before, at, 0, valid)
		item.State, _ = quota.SettleSession(p, item.State, at, added)
		if earning(item, before, at) && err == nil {
			ids := make(map[string][]int64)
			for i, app := range p.Apps {
				ids[app] = []int64{int64(i + 1)}
			}
			item, err = r.earn(item, before, at, ids)
		}
		live = recordActivity(prev, before, item, at, bytes, apps)
	}
	r.view.ChargedSeconds += max(0, item.State.Used-before.Used)
	if quota.Reason(p, item.State, at) != "" {
		r = r.reset("限制期间暂停计时")
	}
	return item, live, r, err
}
