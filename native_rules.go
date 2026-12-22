package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"lansteward/internal/ikuai"
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

type verifiedRule struct {
	ikuai.RuleStatus
	scope usage.Scope
}

// Revalidate both the rule selectors and the external group membership.
// A changed group must never justify enabling the switch. Releasing an
// enrolled rule at expiry does not depend on a successful group lookup.
func (router *nativeSource) checkRule(ctx context.Context, binding nativeBinding, desired bool) (verifiedRule, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := ikuai.ReadRule(ctx, router.cfg, binding.Rule)
	if err != nil {
		return verifiedRule{}, err
	}
	if status.Enabled && !desired {
		status, err = ikuai.SetRule(ctx, router.cfg, binding.Rule, false)
		if err != nil {
			return verifiedRule{}, err
		}
	}
	if len(status.Groups) != len(binding.Groups) {
		return verifiedRule{}, errors.New("iKuai group binding count mismatch")
	}
	names := slices.Clone(status.Apps)
	for _, g := range binding.Groups {
		if !slices.Contains(status.Groups, g.Name) {
			return verifiedRule{}, errors.New("unbound iKuai protocol group")
		}
		names = append(names, g.Members...)
	}
	if err = ikuai.VerifyGroups(ctx, router.cfg, binding.Groups); err != nil {
		return verifiedRule{}, err
	}
	if desired && !status.Enabled {
		status, err = ikuai.SetRule(ctx, router.cfg, binding.Rule, true)
		if err != nil {
			return verifiedRule{}, err
		}
	}
	return verifiedRule{RuleStatus: status, scope: usage.NewScope(names)}, nil
}

// Caller holds n.op. Commit the intent first, then start the break on a
// verified enabled readback. Local meter acknowledgements cannot start it.
func (s *service) syncNative(ctx context.Context, n *nativeTimer) error {
	if n.pendingEdit != nil {
		if err := s.reconcileRuleSelection(ctx, n); err != nil {
			n.nextPoll = time.Now().Add(5 * time.Second)
			return err
		}
	}
	q := s.usage
	q.mu.Lock()
	a := q.items[n.position(q)]
	desired := quota.Reason(a.Policy, a.State, time.Now().Unix()) != ""
	q.mu.Unlock()
	status, err := s.router.checkRule(ctx, n.nativeBinding, desired)
	// A rest or a daily cap can expire during the authenticated round trip.
	// Release through the same pinned rule and readback path, without holding
	// the quota lock. A pending break starts only after confirmation below.
	if err == nil && status.Enabled && quota.Reason(a.Policy, a.State, time.Now().Unix()) == "" {
		status, err = s.router.checkRule(ctx, n.nativeBinding, false)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now().Unix()
	n.checked = now
	if err != nil {
		n.meter = n.meter.interrupt("爱快规则尚未确认")
		n.view.Confirmed = false
		n.view.Ready = false
		n.view.Status = "爱快规则或协议组核对失败，暂停计时并重试"
		return err
	}
	n.scope = status.scope
	n.view.Confirmed = true
	n.view.Enabled = status.Enabled
	n.view.Groups = status.Groups
	n.view.Protocols = status.Apps
	n.view.Status = n.view.message(a.Policy.Enabled)
	a.State = quota.Tick(a.Policy, a.State, now)
	if status.Enabled && a.State.Pending {
		a.State = quota.Confirm(a.Policy, a.State, now)
	}
	return s.commitNativeLocked(n, a, now)
}
