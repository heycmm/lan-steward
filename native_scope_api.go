package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"lansteward/internal/catalog"
	"lansteward/internal/ikuai"
)

// Scope edits deliberately have no fields for device identity, schedule,
// time budgets, enablement or arbitrary router request bodies.
type scopeRequest struct {
	Version   string   `json:"version"`
	Protocols []string `json:"protocols"`
	Groups    []string `json:"groups"`
}

type scopeView struct {
	scopeRequest
	Client      string                `json:"client"`
	MAC         string                `json:"mac"`
	RuleID      int                   `json:"rule_id"`
	Enabled     bool                  `json:"enabled"`
	Blocking    bool                  `json:"blocking"`
	VideoApp    string                `json:"video_app,omitempty"`
	Entries     []catalog.Entry       `json:"entries"`
	PriorLabels []string              `json:"prior_labels,omitempty"`
	Available   []ikuai.ProtocolGroup `json:"available_groups"`
}

func sameNames(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func (s *service) readRuleScope(ctx context.Context, n *nativeTimer) (scopeView, error) {
	status, err := ikuai.ReadRule(ctx, s.router.cfg, n.Rule)
	if err != nil {
		return scopeView{}, err
	}
	groups, err := ikuai.ReadProtocolGroups(ctx, s.router.cfg)
	if err != nil {
		return scopeView{}, err
	}
	if len(n.Groups) != len(status.Groups) {
		return scopeView{}, errors.New("router group count has changed")
	}
	for _, b := range n.Groups {
		i := slices.IndexFunc(groups, func(g ikuai.ProtocolGroup) bool { return g.Name == b.Name })
		if i < 0 || !slices.Contains(status.Groups, b.Name) || !sameNames(groups[i].Members, b.Members) {
			return scopeView{}, errors.New("router group membership changed")
		}
	}
	s.mu.Lock()
	idx := s.index
	s.mu.Unlock()
	q := s.usage
	q.mu.Lock()
	p := q.items[n.position(q)].Policy
	q.mu.Unlock()
	// Pin the reviewed catalog, including the group expansions shown to the
	// user. The edit is invalidated when the managed switch changes too.
	ordered := slices.Clone(groups)
	slices.SortFunc(ordered, func(a, b ikuai.ProtocolGroup) int { return strings.Compare(a.Name, b.Name) })
	for i, g := range ordered {
		ordered[i].Members = slices.Sorted(slices.Values(g.Members))
	}
	raw, err := json.Marshal(ordered)
	if err != nil {
		return scopeView{}, err
	}
	version := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(raw, "|%s|%s|%s|%t|%t", idx.version, n.ID, status.Fingerprint, status.Enabled, p.Enabled)))
	return scopeView{
		scopeRequest: scopeRequest{Version: version, Protocols: append([]string{}, status.Apps...), Groups: append([]string{}, status.Groups...)},
		Client:       n.Client, MAC: n.Rule.MAC, RuleID: n.Rule.ID, Enabled: p.Enabled, Blocking: status.Enabled, VideoApp: p.VideoApp,
		PriorLabels: n.priorLabels, Entries: append([]catalog.Entry{}, idx.data.nativeEntries...), Available: append([]ikuai.ProtocolGroup{}, groups...),
	}, nil
}

func validateScopeRequest(v scopeView, r scopeRequest) ([]ikuai.ProtocolGroup, error) {
	if r.Protocols == nil || r.Groups == nil || len(r.Protocols)+len(r.Groups) == 0 {
		return nil, errors.New("至少保留一项应用或协议组。若要暂停整条规则，请停用配额。")
	}
	// A cached DNS mapping is not evidence of a selectable iKuai protocol.
	allowed := make(map[string]bool, len(v.Entries))
	for _, e := range v.Entries {
		allowed[e.Name] = true
	}
	for _, name := range v.PriorLabels {
		allowed[name] = true
	}
	for _, name := range v.Protocols {
		allowed[name] = true
	}
	available := make(map[string]ikuai.ProtocolGroup, len(v.Available))
	for _, g := range v.Available {
		available[g.Name] = g
		for _, member := range g.Members {
			allowed[member] = true
		}
	}
	for _, name := range r.Protocols {
		if !allowed[name] || name == "" || strings.TrimSpace(name) != name {
			return nil, errors.New("所选协议重复或不在爱快目录，请刷新范围后重选")
		}
		delete(allowed, name)
	}
	selected := make([]ikuai.ProtocolGroup, 0, len(r.Groups))
	for _, name := range r.Groups {
		group, ok := available[name]
		if !ok || len(group.Members) == 0 {
			return nil, errors.New("协议组为空、重复或已失效，请重新核对")
		}
		selected = append(selected, group)
		delete(available, name)
	}
	return selected, nil
}

func scopeFailure(w http.ResponseWriter, id int, err error, message string) {
	slog.Warn("native rule selection failed", "rule_id", id, "error", err)
	http.Error(w, message, http.StatusBadGateway)
}

func (s *service) ruleScope(w http.ResponseWriter, r *http.Request) {
	if !isScopeSocket(r) || s.router == nil || observeOnly() || standalone() {
		http.Error(w, "请从已登录的管理端编辑爱快规则", http.StatusForbidden)
		return
	}
	n := s.timerFor(r.PathValue("id"))
	if n == nil {
		http.Error(w, "未找到绑定的配额，请刷新", http.StatusNotFound)
		return
	}
	var input scopeRequest
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || len(input.Version) != 64 {
			http.Error(w, "规则请求格式不正确，请刷新后重试", http.StatusBadRequest)
			return
		}
	}
	n.op.Lock()
	defer n.op.Unlock()
	timeout := 12 * time.Second
	if r.Method == http.MethodGet {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	if n.pendingEdit != nil {
		if r.Method != http.MethodGet {
			http.Error(w, "正在核对上一次保存结果，请稍后刷新", http.StatusConflict)
			return
		}
		// A read is the documented recovery path for an uncertain save.
		// Prefer reconciling the pending journal; if the router matches neither
		// reviewed scope, re-pin to the actual authenticated readback so the
		// operator can inspect and edit instead of being locked out forever.
		if err := s.reconcileRuleSelection(ctx, n); err != nil {
			if adoptErr := s.adoptPendingRule(ctx, n); adoptErr != nil {
				scopeFailure(w, n.Rule.ID, errors.Join(err, adoptErr), "未能核对爱快规则，未保存。请核对设备绑定和网关连接。")
				return
			}
			slog.Warn("adopted router rule scope after unresolved pending edit", "rule_id", n.Rule.ID, "error", err)
		}
	}
	current, err := s.readRuleScope(ctx, n)
	if err != nil {
		scopeFailure(w, n.Rule.ID, err, "未能确认爱快原规则或协议组，未保存。请核对设备绑定和网关连接。")
		return
	}
	if r.Method == http.MethodGet {
		send(w, current)
		return
	}
	if input.Version != current.Version {
		http.Error(w, "规则、开关或目录已变化，请重新读取再选择", http.StatusConflict)
		return
	}
	groups, err := validateScopeRequest(current, input)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if sameNames(input.Protocols, current.Protocols) && sameNames(input.Groups, current.Groups) {
		send(w, current.scopeRequest)
		return
	}
	q := s.usage
	q.mu.Lock()
	policy := q.items[n.position(q)].Policy
	q.mu.Unlock()
	if policy.Plan != nil && len(policy.Plan.Rules) > 0 {
		labels := slices.Clone(input.Protocols)
		for _, g := range groups {
			labels = append(labels, g.Members...)
		}
		s.mu.Lock()
		idx := s.index
		s.mu.Unlock()
		if err := validateRewardApps(policy, nativeRewardApps(labels, idx)); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	edit, err := ikuai.PrepareRuleEdit(ctx, s.router.cfg, n.Rule, n.Groups, input.Protocols, groups)
	if err != nil || edit.Enabled != current.Blocking {
		scopeFailure(w, n.Rule.ID, err, "写入前核对失败，未修改。请重新读取爱快规则。")
		return
	}
	// Keep reviewed labels absent from the application catalog (including
	// whole categories) selectable after the user deselects them.
	known := make(map[string]bool, len(current.Entries))
	for _, e := range current.Entries {
		known[e.Name] = true
	}
	priorBefore := slices.Clone(n.priorLabels)
	prior := slices.Clone(current.PriorLabels)
	for _, name := range current.Protocols {
		if !known[name] && !slices.Contains(prior, name) {
			prior = append(prior, name)
		}
	}
	n.priorLabels = prior
	if err = n.saveSelection(n.Rule.Fingerprint, n.Groups, &edit); err != nil {
		slog.Error("native rule preflight storage failed", "rule_id", n.Rule.ID, "error", err)
		http.Error(w, "无法保存修改记录，未更改爱快。请检查网关存储。", 500)
		return
	}
	n.pendingEdit = &edit
	// Journal first, then give the router write its own budget even if the
	// earlier read or prepare used most of the request deadline.
	applyCtx, applyCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer applyCancel()
	status, err := ikuai.ApplyRuleEdit(applyCtx, s.router.cfg, edit)
	if errors.Is(err, ikuai.ErrRulePreflight) {
		// No PUT was sent, so the journal can be cleared without risking a
		// delayed router write landing later.
		n.priorLabels = priorBefore
		if saveErr := n.saveSelection(n.Rule.Fingerprint, n.Groups, nil); saveErr != nil {
			s.markUnverified(n)
			scopeFailure(w, n.Rule.ID, errors.Join(err, saveErr), "本次未提交修改，但待确认记录更新失败。请检查网关存储后重试。")
			return
		}
		n.pendingEdit = nil
		n.checked = 0
		n.nextPoll = time.Time{}
		scopeFailure(w, n.Rule.ID, err, "爱快规则在核对后发生变化，本次未提交修改。请重新读取规则后重试。")
		return
	}
	if errors.Is(err, ikuai.ErrRuleUnchanged) {
		if saveErr := s.publishSelection(n, status, n.Groups); saveErr != nil {
			s.markUnverified(n)
			scopeFailure(w, n.Rule.ID, saveErr, "爱快保留原规则，本地正在重新核对。")
			return
		}
		scopeFailure(w, n.Rule.ID, err, "爱快未接受本次修改，原规则已保留。请检查令牌权限或缩小选择范围。")
		return
	}
	if err == nil {
		err = s.publishSelection(n, status, edit.Bindings())
	}
	if err != nil {
		s.markUnverified(n)
		scopeFailure(w, n.Rule.ID, err, "尚未确认爱快保存结果。后台会重新读取，请先刷新核对，不要重复提交。")
		return
	}
	send(w, scopeRequest{Protocols: append([]string{}, status.Apps...), Groups: append([]string{}, status.Groups...)})
}

// adoptPendingRule re-pins the binding to the authenticated router readback
// when a pending journal matches neither the old nor the attempted scope.
// It never writes to the router.
func (s *service) adoptPendingRule(ctx context.Context, n *nativeTimer) error {
	status, err := ikuai.ReadRule(ctx, s.router.cfg, ikuai.NativeRule{ID: n.Rule.ID, MAC: n.Rule.MAC})
	if err != nil {
		return err
	}
	live, err := ikuai.ReadProtocolGroups(ctx, s.router.cfg)
	if err != nil {
		return err
	}
	byName := make(map[string]ikuai.ProtocolGroup, len(live))
	for _, group := range live {
		byName[group.Name] = group
	}
	groups := make([]ikuai.Group, 0, len(status.Groups))
	seen := make(map[string]bool, len(status.Groups))
	for _, name := range status.Groups {
		group, ok := byName[name]
		if !ok || seen[name] || len(group.Members) == 0 {
			return errors.New("router group reference is missing or has no members")
		}
		seen[name] = true
		groups = append(groups, ikuai.Group{Name: group.Name, Members: slices.Clone(group.Members)})
	}
	return s.publishSelection(n, status, groups)
}
