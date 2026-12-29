package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"

	"lansteward/internal/quota"
)

type timePlanView struct {
	quota.Totals
	Version       string   `json:"version"`
	Apps          []string `json:"apps"`
	Cap           int64    `json:"cap_seconds"`
	Tomorrow      string   `json:"tomorrow"`
	TomorrowDaily int64    `json:"tomorrow_daily_seconds"`
	Restricted    bool     `json:"restricted"`
	Boundary      int64    `json:"boundary"`
}

// Pin edits to the policy, the enrolled apps and the adjustment history.
// Advancing the normal counter or a goal's progress must not close an editor.
func planVersion(a allowance, n *nativeTimer) string {
	var pin string
	if n != nil {
		pin = n.Rule.Fingerprint
	}
	var entries []quota.Grant
	var penalties []quota.Penalty
	if a.State.Rewards != nil {
		entries = a.State.Rewards.Entries
		penalties = a.State.Rewards.Penalties
	}
	b, err := json.Marshal(struct {
		Policy    quota.Policy
		Scope     string
		Entries   []quota.Grant
		Penalties []quota.Penalty `json:",omitempty"`
	}{a.Policy, pin, entries, penalties})
	if err != nil {
		slog.Error("cannot encode the quota version, disabling plan edits", "error", err)
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Native policy.apps may predate a protocol edit. Resolve eligibility from
// verified selectors and their members, never the stale list on its own.
func nativeRewardApps(labels []string, idx *index) []string {
	var names []string
	for _, label := range labels {
		// A reviewed protocol absent from the current catalog may still
		// be the exact name reported by the router.
		members := idx.nativeMembers[label]
		if _, exact := idx.names[label]; exact || len(members) == 0 {
			names = append(names, label)
		}
		names = append(names, members...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func rewardApps(p quota.Policy, n *nativeTimer, idx *index) []string {
	if n == nil {
		return p.Apps
	}
	if !n.view.Confirmed {
		return nil
	}
	labels := slices.Clone(n.view.Protocols)
	for _, group := range n.Groups {
		labels = append(labels, group.Members...)
	}
	return nativeRewardApps(labels, idx)
}

func planView(a allowance, n *nativeTimer, idx *index, now int64) *timePlanView {
	p := a.Policy
	restricted, boundary := quota.Schedule(p, now)
	tomorrow := quota.Tomorrow(now)
	return &timePlanView{
		Totals: quota.Limits(p, a.State), Version: planVersion(a, n), Apps: rewardApps(p, n, idx),
		Cap: quota.BonusCap(p), Restricted: restricted, Boundary: boundary,
		Tomorrow: tomorrow, TomorrowDaily: max(0, p.DailySeconds-a.State.PenaltySeconds(tomorrow)),
	}
}

func validateRewardApps(p quota.Policy, apps []string) error {
	if p.Plan != nil {
		for _, r := range p.Plan.Rules {
			if r.Enabled && !slices.Contains(apps, r.App) {
				return errors.New("奖励应用不在当前已核对的范围，请先调整奖励规则或应用范围")
			}
		}
	}
	return nil
}

type quotaChange struct {
	action    string
	policy    quota.Policy
	until     int64
	version   string
	award     quota.Award
	deduction quota.Deduction
	day       string
	revokeID  string
}

func readChange(action string, d *json.Decoder) (quotaChange, error) {
	change := quotaChange{action: action}
	switch action {
	case "save":
		var input struct {
			quota.Policy
			Version string `json:"if_match"`
		}
		if d.Decode(&input) != nil {
			return change, errors.New("请检查配额和计划字段")
		}
		if input.Plan != nil {
			if input.Plan.Windows == nil {
				input.Plan.Windows = []quota.Period{}
			}
			if input.Plan.Rules == nil {
				input.Plan.Rules = []quota.RewardRule{}
			}
		}
		change.policy, change.version = input.Policy, input.Version
	case "reward":
		var input struct {
			ID      string `json:"id"`
			Version string `json:"if_match"`
			quota.Award
		}
		if d.Decode(&input) != nil || input.ID == "" || input.Version == "" || input.Day == "" {
			return change, errors.New("请提供配额、版本、今天的日期和奖励明细")
		}
		change.policy.ID, change.version, change.award = input.ID, input.Version, input.Award
	case "penalty":
		var input struct {
			ID      string `json:"id"`
			Version string `json:"if_match"`
			quota.Deduction
		}
		if d.Decode(&input) != nil || input.ID == "" || input.Version == "" || input.Day == "" || input.EffectiveDay == "" {
			return change, errors.New("请提供配额、版本、今天的日期和扣时生效日期")
		}
		change.policy.ID, change.version, change.deduction = input.ID, input.Version, input.Deduction
	case "revoke", "revoke-penalty":
		var input struct {
			ID        string `json:"id"`
			Version   string `json:"if_match"`
			Day       string `json:"day"`
			GrantID   string `json:"grant_id"`
			PenaltyID string `json:"penalty_id"`
		}
		if d.Decode(&input) != nil || input.ID == "" || input.Version == "" || input.Day == "" {
			return change, errors.New("请核对撤销奖惩的配额、日期和记录编号")
		}
		change.policy.ID, change.version, change.day = input.ID, input.Version, input.Day
		switch {
		case action == "revoke" && input.GrantID != "" && input.PenaltyID == "":
			change.revokeID = input.GrantID
		case action == "revoke-penalty" && input.PenaltyID != "" && input.GrantID == "":
			change.revokeID = input.PenaltyID
		default:
			return change, errors.New("请提供与撤销操作匹配的唯一记录编号")
		}
	case "resume":
		var input struct {
			ID    string `json:"id"`
			Until int64  `json:"rest_until"`
		}
		if d.Decode(&input) != nil || input.ID == "" || input.Until <= 0 {
			return change, errors.New("请提供配额编号和当前休息截止时间")
		}
		change.policy.ID, change.until = input.ID, input.Until
	default:
		var input struct {
			ID string `json:"id"`
		}
		if d.Decode(&input) != nil || input.ID == "" {
			return change, errors.New("缺少配额编号")
		}
		change.policy.ID = input.ID
	}
	return change, nil
}
