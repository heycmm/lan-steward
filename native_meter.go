package main

import (
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

// A plan contains only validated selectors and timing options. The meter has
// no reference to the router, credentials, service locks or persistent files.
type nativePlan struct {
	scope         usage.Scope
	session       *sessionConfig
	reportSeconds int64
}

type nativeMeter struct {
	previous usage.Snapshot
	batch    reportWindow
	report   batchStatus
	run      sessionRun
	trial    trialRun
}

// A frame is a proposed transition. Publish it only after saving any change
// to the corresponding allowance. All reference fields are read-only inputs.
type nativeFrame struct {
	item  allowance
	live  activity
	meter nativeMeter
}

func (m nativeMeter) interrupt(reason string) nativeMeter {
	m.report.CandidateSeconds = 0
	m.report.BatchStatus = ""
	return nativeMeter{report: m.report, run: m.run.interrupted(reason), trial: m.trial.interrupted(reason)}
}

func (plan nativePlan) enforces(p quota.Policy) bool {
	return plan.session != nil && plan.session.Mode == sessionEnforce && p.Clock == quota.ClockTraffic
}

func (plan nativePlan) requiresCounters(p quota.Policy) bool {
	return p.Clock == quota.ClockTraffic && (plan.reportSeconds > 0 || plan.enforces(p))
}

// Both meters see the same delta, but only one can advance the allowance.
// A failed comparison cannot discard the independent, authoritative sample.
func (f nativeFrame) measure(plan nativePlan, current usage.Snapshot, at int64) (nativeFrame, error) {
	// Idempotence includes the comparison history and the counter baseline.
	if at > 0 && (at == f.live.end || at == f.item.State.LastSample) {
		return f, nil
	}
	p, before := f.item.Policy, f.item.State
	m := f.meter
	delta := plan.scope.Measure(m.previous, current, p.VideoApp)
	m.previous = current
	m.report.ReportWindowSeconds = plan.reportSeconds
	active := plan.session != nil && p.Clock == quota.ClockTraffic
	var added int64
	var err error
	if active {
		m.run = m.run.start(*plan.session, at)
		m.run, added, err = m.run.observe(delta, at, before.LastSample, p.ThresholdBPS)
	} else if plan.session != nil {
		m.run = m.run.start(*plan.session, at).interrupted("固定倒计时期间不作比较")
	}
	switch {
	case plan.enforces(p):
		f.item.State = quota.Sample(p, before, at, 0, true)
		f.item.State, _ = quota.SettleSession(p, f.item.State, at, added)
		if earning(f.item, before, at) && err == nil {
			ids := make(map[string][]int64)
			for _, c := range delta.Matched {
				ids[c.Name] = append(ids[c.Name], c.ID)
			}
			f.item, err = m.run.earn(f.item, before, at, ids)
		}
		f.live = recordActivity(f.live, before, f.item, at, 0, nil)
		m.report.ReportWindowSeconds = 0
	case plan.reportSeconds > 0 && p.Clock == quota.ClockTraffic:
		f.item, f.live, m.batch, m.report = reportSample(f.item, delta, at, f.live, m.batch, m.report)
	default:
		f.item, f.live = nativeSample(f.item, delta, at, f.live)
	}
	charged := max(0, f.item.State.Used-before.Used)
	if active {
		m.run.view.ChargedSeconds += charged
	}
	if p.Clock == quota.ClockTraffic {
		m.trial = m.trial.observe(p, delta, at, before.LastSample, charged, plan.reportSeconds)
	}
	f.meter = m
	return f, err
}
