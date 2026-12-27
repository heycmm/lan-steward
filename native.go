package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"lansteward/internal/ikuai"
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

// One gateway shares the online inventory for a sampling second. Each timer
// has its own identity, counter baselines, quota and verified rule switch.
type nativeSource struct {
	cfg    ikuai.Config
	reader *ikuai.ActivityReader
}

type nativeStatus struct {
	Session *sessionView `json:"session,omitempty"`
	Trial   *trialView   `json:"trial,omitempty"`
	batchStatus
	Ready        bool          `json:"ready"`
	Online       bool          `json:"online"`
	Confirmed    bool          `json:"confirmed"`
	Enabled      bool          `json:"enabled"`
	Status       string        `json:"status"`
	LastSample   int64         `json:"last_sample"`
	RuleID       int           `json:"rule_id"`
	Protocols    []string      `json:"protocols"`
	Groups       []string      `json:"groups"`
	GroupDetails []ikuai.Group `json:"group_details,omitempty"`
}

type nativeTimer struct {
	nativeBinding
	anchor      string
	pendingEdit *ikuai.RuleEdit
	priorLabels []string
	// Serialize each device's edits, sample and rule check. Router I/O never
	// holds usage.mu. Both meter and view are published under usage.mu.
	op       sync.Mutex
	meter    nativeMeter
	traffic  deviceHistory
	scope    usage.Scope
	view     nativeStatus
	nextPoll time.Time
	checked  int64
}

func (n *nativeTimer) plan() nativePlan {
	return nativePlan{scope: n.scope, session: n.Session, reportSeconds: n.ReportWindowSeconds}
}

func (n *nativeTimer) status(now int64) nativeStatus {
	v := n.view
	v.GroupDetails = n.Groups
	v.batchStatus = n.meter.report
	if trial := n.meter.trial.view; sameBeijingDay(trial.Since, now) {
		v.Trial = &trial
	}
	if n.Session == nil || n.Session.Mode != sessionEnforce {
		v.ReportWindowSeconds = n.ReportWindowSeconds
	}
	if n.Session != nil {
		compare := n.meter.run.view
		compare.sessionConfig = *n.Session
		if compare.Since == 0 {
			compare.Since = now
		}
		if !v.Ready {
			compare.Status = "等待爱快采样"
		}
		v.Session = &compare
	}
	return v
}

// Client reports on some firmware use numeric ranges as category labels.
// Resolve the exact router-reported application via the existing public
// iKuai names index. No local DNS or address signatures participate.
func (s *service) nativeLabels(snapshot ikuai.ClientSnapshot) ikuai.ClientSnapshot {
	s.mu.Lock()
	idx := s.index
	s.mu.Unlock()
	snapshot.Apps = slices.Clone(snapshot.Apps)
	for i, app := range snapshot.Apps {
		entry, ok := idx.names[app.Name]
		if !ok || idx.localNames[app.Name] || entry.ID != nil && *entry.ID != app.ID {
			continue
		}
		snapshot.Apps[i].Level1 = entry.Category
		snapshot.Apps[i].Level2 = entry.Subcategory
	}
	return snapshot
}

// Only this timer can edit the bound policy while n.op is held. Other
// devices may change q.items in the meantime, so resolve the ID at commit.
func (s *service) commitNativeLocked(n *nativeTimer, item allowance, at int64) error {
	q := s.usage
	pos := n.position(q)
	prior := q.items[pos]
	if !needsCheckpoint(prior, item) {
		q.items[pos] = item
		return nil
	}
	next := slices.Clone(q.items)
	next[pos] = item
	return s.reconcile(next, at, true)
}

func (v nativeStatus) message(enabled bool) string {
	switch {
	case v.Enabled:
		return "爱快已确认阻断开关开启"
	case !enabled:
		return "配额已停用"
	case v.Online:
		return "按爱快识别的应用流量累计"
	default:
		return "等待设备接入爱快，未累计用时"
	}
}

// Handle a due rule switch before querying the online table. The same
// clock transition seeds the sample if no switch is due.
func (s *service) beginNative(n *nativeTimer, at int64) (nativeFrame, bool, error) {
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.items[n.position(q)]
	item.State = quota.Tick(item.Policy, item.State, at)
	desired := quota.Reason(item.Policy, item.State, at) != ""
	retry := n.view.Confirmed || at-n.checked >= 3
	if retry && (item.State.Pending || desired != n.view.Enabled) {
		if err := s.commitNativeLocked(n, item, at); err != nil {
			return nativeFrame{}, false, err
		}
		n.meter = n.meter.interrupt("限制状态变更")
		delete(q.activity, n.ID)
		return nativeFrame{}, true, nil
	}
	return nativeFrame{item: item, live: q.activity[n.ID], meter: n.meter}, false, nil
}

func (f nativeFrame) transition(plan nativePlan, view nativeStatus, snapshot usage.Snapshot, at int64, sampleErr error) (nativeFrame, nativeStatus, error) {
	view.Online = snapshot.Online && sampleErr == nil
	view.Ready = sampleErr == nil && view.Confirmed
	view.LastSample = 0
	if sampleErr != nil {
		view.Status = "爱快采样失败，暂停计时并重试"
		if errors.Is(sampleErr, ikuai.ErrClientConflict) {
			f.item.Conflict = true
			view.Status = "设备地址归属冲突，已暂停计时"
		}
	} else if view.Confirmed {
		view.Status = view.message(f.item.Policy.Enabled)
		if snapshot.Online {
			f.item.Conflict = false
			view.LastSample = at
		}
	}
	if view.Ready && view.Online && !view.Enabled && f.item.Policy.Enabled && quota.Reason(f.item.Policy, f.item.State, at) == "" {
		next, err := f.measure(plan, snapshot, at)
		return next, view, err
	}
	if plan.session != nil {
		f.meter.run = f.meter.run.start(*plan.session, at)
	}
	f.meter = f.meter.interrupt(view.Status)
	f.live = activity{}
	if sampleErr != nil && f.item.State.LastSample != 0 {
		if sameBeijingDay(f.meter.trial.view.Since, at) && at > f.item.State.LastSample {
			f.meter.trial.view.Missing += at - f.item.State.LastSample
		}
		f.item.State = quota.Sample(f.item.Policy, f.item.State, at, 0, false)
	}
	f.item.State.LastSample = 0
	return f, view, nil
}

func (s *service) publishNative(n *nativeTimer, f nativeFrame, view nativeStatus, snapshot usage.Snapshot, at int64) error {
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := s.commitNativeLocked(n, f.item, at); err != nil {
		n.meter = n.meter.interrupt("保存失败，重新采样")
		n.view.Ready = false
		n.view.Status = "配额保存失败，重新采样"
		return err
	}
	if view.Ready && view.Online && f.item.Policy.Enabled && !f.item.Conflict {
		n.traffic = n.traffic.observe(snapshot, at)
	} else {
		n.traffic = deviceHistory{}
	}
	n.meter, n.view, q.activity[n.ID] = f.meter, view, f.live
	return nil
}

// Anchor the cadence to the ticker, not to the previous handler's latency.
// Use elapsed monotonic time for the phase and the current wall clock for
// the quota day. A late handler observes only its current slot.
func nativeSlot(origin, start, next time.Time) (time.Time, bool) {
	slot := start.Add(-(start.Sub(origin) % time.Second))
	return slot, !slot.Before(next)
}

func (s *service) tickNative(ctx context.Context, n *nativeTimer, origin time.Time) error {
	n.op.Lock()
	defer n.op.Unlock()
	start := time.Now()
	slot, ready := nativeSlot(origin, start, n.nextPoll)
	if !ready {
		return nil
	}
	at := slot.Unix()
	n.nextPoll = slot.Add(time.Second)
	if n.pendingEdit != nil {
		return s.syncNative(ctx, n)
	}
	f, due, err := s.beginNative(n, at)
	if err != nil {
		return err
	}
	if due {
		return s.syncNative(ctx, n)
	}
	snapshot, sampleErr := s.router.reader.SampleAt(ctx, n.Client, n.Rule.MAC, at)
	if ctx.Err() != nil {
		return nil
	}
	if sampleErr == nil && time.Since(start) > 2*time.Second {
		sampleErr = errors.New("stale iKuai activity sample")
	}
	plan := n.plan()
	if sampleErr == nil && snapshot.Online && plan.requiresCounters(f.item.Policy) && !snapshot.DeviceValid {
		sampleErr = errors.New("online table lacks device counters for batched application reports")
	}
	if sampleErr != nil {
		slog.Warn("iKuai client sample unavailable", "rule_id", n.Rule.ID, "error", sampleErr)
	} else if snapshot.Online && n.view.Confirmed && !n.view.Enabled && f.item.Policy.Enabled {
		f.item.MAC = n.Rule.MAC
		snapshot = s.nativeLabels(snapshot)
	}
	next, view, err := f.transition(plan, n.view, snapshot, at, sampleErr)
	if err != nil {
		slog.Warn("session sample discarded", "rule_id", n.Rule.ID, "error", err)
	}
	if err := s.publishNative(n, next, view, snapshot, at); err != nil {
		return err
	}
	a := next.item
	desired := quota.Reason(a.Policy, a.State, at) != ""
	if sampleErr == nil && !view.Online && view.Confirmed && !desired && !view.Enabled {
		delay := 4 * time.Second
		if a.Policy.Enabled && a.Policy.Plan != nil && len(a.Policy.Plan.Windows) > 0 {
			// Never sleep across a schedule change while the device is offline.
			delay = min(delay, time.Duration(60-at%60)*time.Second)
		}
		if a.State.Deadline > 0 {
			if until := time.Unix(a.State.Deadline, 0).Sub(slot); until < delay {
				delay = until
			}
		}
		if delay < 0 {
			delay = 0
		}
		n.nextPoll = slot.Add(delay)
	}
	if view.Confirmed && (desired != view.Enabled || a.State.Pending || at-n.checked >= 15) || !view.Confirmed && at-n.checked >= 3 {
		return s.syncNative(ctx, n)
	}
	return nil
}

func (s *service) runNative(ctx context.Context, n *nativeTimer) error {
	origin := time.Now()
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		if err := s.tickNative(ctx, n, origin); err != nil && ctx.Err() == nil {
			slog.Warn("iKuai synchronization will retry", "rule_id", n.Rule.ID, "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
	}
}
