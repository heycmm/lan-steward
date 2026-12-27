package main

import (
	"errors"

	"lansteward/internal/session"
	"lansteward/internal/usage"
)

const (
	sessionCompare     = "compare"
	sessionEnforce     = "enforce"
	sessionMaxWindow   = 90
	sessionQuietWindow = 60
	sessionMinPeak     = 32 * 1024
)

// Only a protected timer binding or the gateway configuration can enable enforcement.
type sessionConfig struct {
	Mode     string `json:"mode"`
	MinBytes int64  `json:"min_bytes"`
}

func (c *sessionConfig) validate() error {
	if c == nil {
		return nil
	}
	if !session.Available() {
		return errors.New("session timing needs a cgo-enabled gateway")
	}
	if c.Mode != sessionCompare && c.Mode != sessionEnforce {
		return errors.New("invalid session timing mode")
	}
	if c.MinBytes < 1 || c.MinBytes > 1<<40 {
		return errors.New("invalid application burst threshold")
	}
	return nil
}

type sessionView struct {
	sessionConfig
	Since            int64  `json:"since"`
	Reports          int64  `json:"reports"`
	CandidateSeconds int64  `json:"candidate_seconds"`
	EstimatedSeconds int64  `json:"estimated_seconds"`
	ChargedSeconds   int64  `json:"charged_seconds"`
	LastReportAt     int64  `json:"last_report_at"`
	LastAdded        int64  `json:"last_added"`
	Status           string `json:"status"`
}

// History is immutable once published. Only the latest two complete reports
// are retained; no addresses or application IDs go into the comparison log.
type sessionRun struct {
	view sessionView
	// Display only. Every interruption, silent minute or miss clears the anchor.
	projectFrom  int64
	history      *session.History
	confirmed    *confirmation
	report       appReport
	seconds      int64
	silent       int64
	leadingPause int64
}

func (r sessionRun) interrupted(reason string) sessionRun {
	v := r.view
	v.CandidateSeconds = 0
	v.Status = reason
	return sessionRun{view: v}
}

func (r sessionRun) start(c sessionConfig, at int64) sessionRun {
	if r.view.Since == 0 || (at+28800)/86400 != (r.view.Since+28800)/86400 {
		return sessionRun{view: sessionView{sessionConfig: c, Since: at, Status: "等待首批应用数据"}}
	}
	return r
}

func (r sessionRun) observe(d usage.Delta, at, last, threshold int64) (sessionRun, int64, error) {
	if !d.DeviceContinuous || at != last+1 || (at+28800)%86400 == 0 || last <= 0 {
		return r.interrupted("正在建立计时基线"), 0, nil
	}
	report, total, ok := r.report.observe(d, threshold)
	if !d.Complete || !ok {
		return r.interrupted("上报中断，已清除候选"), 0, nil
	}
	silent := total == 0 && d.DeviceBytes == 0
	if silent {
		r.seconds++
		r.silent++
		// The router omits unchanged application reports. A consecutive full
		// minute of observed device and application silence becomes an empty
		// interval, whether or not an earlier interval was confirmed.
		if r.silent >= sessionQuietWindow {
			// Discard unconfirmed background seconds before the silent run;
			// only the full silent minute enters session history.
			next, err := r.quietInterval(sessionQuietWindow)
			if err != nil {
				return next, 0, err
			}
			next.view.CandidateSeconds = 0
			next.view.Status = "短暂静默，等待新流量确认"
			return sessionRun{view: next.view, history: next.history}, 0, nil
		}
		if r.view.CandidateSeconds > 0 {
			r.view.Status = "等待同一应用再次命中"
		} else {
			r.view.Status = "等待爱快应用上报"
		}
		return r, 0, nil
	}
	if r.seconds >= sessionMaxWindow {
		return r.interrupted("上报中断，已清除候选"), 0, nil
	}
	if r.silent > 0 && r.report.peak == 0 {
		// Device activity can resume before the application dump. Wait for
		// that report before deciding whether to enter the pause in history.
		previousHit := r.view.CandidateSeconds > 0 || r.view.LastAdded > 0
		if previousHit && r.history != nil && r.view.LastReportAt == at-r.silent-1 {
			r.leadingPause = r.silent
		}
		r.seconds -= r.silent
	}
	r.silent = 0
	r.seconds++
	r.report = report
	if total == 0 {
		if r.view.CandidateSeconds > 0 {
			r.view.Status = "等待同一应用再次命中"
		} else {
			r.view.Status = "等待爱快应用上报"
		}
		return r, 0, nil
	}
	var hits []int64
	if r.report.peak >= max(int64(sessionMinPeak), threshold) {
		hits = d.Hits(r.view.MinBytes)
	}
	// A short pause and a weak report must not evict the previous hit
	// as two separate misses. Drop the pause without charging it, unless
	// a full minute passed without a hit or the report can confirm it.
	if r.leadingPause > 0 && (len(hits) > 0 || r.leadingPause+r.seconds >= sessionQuietWindow) {
		next, err := r.quietInterval(r.leadingPause)
		if err != nil {
			return next, 0, err
		}
		r = next
	}
	return r.confirmWindow(hits, at)
}

// Silence cannot earn time on its own. The C engine can bridge one such
// interval only when a later report repeats the same application ID.
func (r sessionRun) quietInterval(seconds int64) (sessionRun, error) {
	next, _, err := r.step(seconds, nil)
	if err != nil {
		return r.interrupted("会话计算异常，已清除候选"), err
	}
	r.history = &next
	return r, nil
}

func (r sessionRun) step(seconds int64, hits []int64) (session.History, int64, error) {
	var prior session.History
	if r.history != nil {
		prior = *r.history
	}
	return session.Step(prior, seconds, hits)
}

// Both the local connection meter and the router adapter settle through
// this single C entry point. The caller chooses the only billing authority.
func (r sessionRun) confirmWindow(hits []int64, at int64) (sessionRun, int64, error) {
	next, added, err := r.step(r.seconds, hits)
	if err != nil {
		return r.interrupted("会话计算异常，已清除候选"), 0, err
	}
	v := r.view
	v.Reports++
	v.LastAdded, v.LastReportAt = added, at
	v.EstimatedSeconds += added
	v.CandidateSeconds = 0
	switch {
	case added > 0:
		v.Status = "已确认活跃区间"
	case len(hits) > 0:
		v.CandidateSeconds = r.seconds
		v.Status = "等待同一应用再次命中"
	default:
		v.Status = "本批未达到会话门槛"
	}
	result := sessionRun{view: v, history: &next}
	if len(hits) > 0 {
		result.projectFrom = at
	}
	if added > 0 && r.history != nil {
		result.confirmed = &confirmation{prior: r.history, hits: hits, seconds: r.seconds}
	}
	return result, added, nil
}
