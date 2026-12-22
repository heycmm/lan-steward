package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"lansteward/internal/ikuai"
	"lansteward/internal/usage"
)

// A rule edit is anchored to the provisioned MAC, device, policy and original
// fingerprint. It never changes the administrator's read-only timer file.
type savedSelection struct {
	Anchor      string           `json:"anchor"`
	Policy      string           `json:"policy"`
	Client      string           `json:"client"`
	Rule        ikuai.NativeRule `json:"rule"`
	Groups      []ikuai.Group    `json:"groups"`
	PriorLabels []string         `json:"prior_labels,omitempty"`
	Pending     *ikuai.RuleEdit  `json:"pending,omitempty"`
}

func (n *nativeTimer) selectionPath() string {
	return fmt.Sprintf(".state/rule-scope-%d.json", n.Rule.ID)
}

func (n *nativeTimer) loadRuleSelection() error {
	raw, err := os.ReadFile(n.selectionPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read selection for rule %d: %w", n.Rule.ID, err)
	}
	var st savedSelection
	if json.Unmarshal(raw, &st) != nil || st.Anchor != n.anchor || st.Policy != n.ID || st.Client != n.Client ||
		st.Rule.ID != n.Rule.ID || st.Rule.MAC != n.Rule.MAC || len(st.Rule.Fingerprint) != 64 ||
		st.Pending != nil && st.Pending.Rule != st.Rule {
		return fmt.Errorf("rule %d selection does not match its original enrollment; review the saved selection before restarting", n.Rule.ID)
	}
	n.Rule.Fingerprint, n.Groups, n.pendingEdit = st.Rule.Fingerprint, st.Groups, st.Pending
	n.priorLabels = st.PriorLabels
	return nil
}

func (n *nativeTimer) saveSelection(pin string, groups []ikuai.Group, pending *ikuai.RuleEdit) error {
	rule := n.Rule
	rule.Fingerprint = pin
	st := savedSelection{Anchor: n.anchor, Policy: n.ID, Client: n.Client, Rule: rule, Groups: groups, Pending: pending, PriorLabels: n.priorLabels}
	if err := writePrivate(n.selectionPath(), st); err != nil {
		return fmt.Errorf("persist scope for rule %d: %w", n.Rule.ID, err)
	}
	dir, err := os.Open(".state")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Caller holds n.op. Only the in-memory publication takes the sampler lock.
func (s *service) publishSelection(n *nativeTimer, status ikuai.RuleStatus, groups []ikuai.Group) error {
	if len(status.Fingerprint) != 64 || len(status.Apps)+len(status.Groups) == 0 || len(status.Groups) != len(groups) {
		return fmt.Errorf("incomplete rule %d selection readback", n.Rule.ID)
	}
	for _, group := range groups {
		if len(group.Members) == 0 || !slices.Contains(status.Groups, group.Name) {
			return fmt.Errorf("invalid rule %d group readback", n.Rule.ID)
		}
	}
	if err := n.saveSelection(status.Fingerprint, groups, nil); err != nil {
		return err
	}
	labels := slices.Clone(status.Apps)
	for _, g := range groups {
		labels = append(labels, g.Members...)
	}
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	n.Rule.Fingerprint, n.Groups, n.pendingEdit = status.Fingerprint, groups, nil
	n.scope = usage.NewScope(labels)
	n.view.Protocols, n.view.Groups = status.Apps, status.Groups
	n.view.Enabled, n.view.Confirmed = status.Enabled, true
	n.view.Status = n.view.message(q.items[n.position(q)].Policy.Enabled)
	n.checked = time.Now().Unix()
	n.nextPoll = time.Time{}
	n.meter = nativeMeter{}
	delete(q.activity, n.ID)
	return nil
}

// A lost response is resolved by reading the router. Never replay a PUT or
// adopt unrelated drift. The next sampler pass also recovers interrupted saves.
func (s *service) reconcileRuleSelection(ctx context.Context, n *nativeTimer) error {
	edit := *n.pendingEdit
	confirm, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	status, err := ikuai.ReconcileRuleEdit(confirm, s.router.cfg, edit)
	if errors.Is(err, ikuai.ErrRuleUnchanged) {
		return s.publishSelection(n, status, n.Groups)
	}
	if err != nil {
		return err
	}
	return s.publishSelection(n, status, edit.Bindings())
}

func (s *service) markUnverified(n *nativeTimer) {
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	n.view.Ready = false
	n.view.Confirmed = false
	n.view.Status = "正在核对爱快保存结果，暂时停止计时"
	n.meter = n.meter.interrupt(n.view.Status)
}
