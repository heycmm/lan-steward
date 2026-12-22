package ikuai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// ErrRulePreflight means ApplyRuleEdit rejected the edit before sending a PUT.
// No router write was attempted, so a pending journal can be cleared safely.
var ErrRulePreflight = errors.New("iKuai L7 preflight failed before update")

// ErrRuleUnchanged means a complete readback still matches the original
// fingerprint, switch and group bindings, not merely that the PUT failed.
var ErrRuleUnchanged = errors.New("iKuai L7 readback still shows the original scope")

// RuleEdit is a server-side journal entry. The API caller must supply only
// confirmed application names, never an edit, fingerprint or router document.
type RuleEdit struct {
	Rule        NativeRule      `json:"rule"`
	Guard       string          `json:"guard"`
	Enabled     bool            `json:"enabled"`
	Apps        []string        `json:"apps"`
	Groups      []ProtocolGroup `json:"groups"`
	PriorGroups []Group         `json:"prior_groups,omitempty"`
}

func (edit RuleEdit) Bindings() []Group {
	result := make([]Group, 0, len(edit.Groups))
	for _, g := range edit.Groups {
		result = append(result, Group{Name: g.Name, Members: slices.Clone(g.Members)})
	}
	return result
}

// Rule bodies remain in memory only and are never logged or journaled.
type scopeSnapshot struct {
	status RuleStatus
	fields map[string]json.RawMessage
	guard  string
	groups []ProtocolGroup
}

func sameNames(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func byGroupName(groups []ProtocolGroup) map[string]ProtocolGroup {
	idx := make(map[string]ProtocolGroup, len(groups))
	for _, g := range groups {
		idx[g.Name] = g
	}
	return idx
}

func validateChoices(apps []string, groups []ProtocolGroup, live map[string]ProtocolGroup) error {
	valid, err := names(apps)
	if err != nil || !slices.Equal(valid, apps) || len(valid)+len(groups) == 0 {
		return errors.New("invalid, duplicate or empty iKuai application selection")
	}
	seen := make(map[string]bool, len(groups))
	for _, g := range groups {
		actual, ok := live[g.Name]
		if !ok || seen[g.Name] || actual.ID != g.ID || len(g.Members) == 0 || !sameNames(actual.Members, g.Members) {
			return errors.New("selected iKuai group is empty, repeated, missing or changed")
		}
		seen[g.Name] = true
	}
	return nil
}

func (s scopeSnapshot) original(edit RuleEdit) bool {
	if s.status.Fingerprint != edit.Rule.Fingerprint || s.status.Enabled != edit.Enabled || s.guard != edit.Guard || len(s.groups) != len(edit.PriorGroups) {
		return false
	}
	actual := byGroupName(s.groups)
	for _, g := range edit.PriorGroups {
		current, ok := actual[g.Name]
		if !ok || !sameNames(g.Members, current.Members) {
			return false
		}
		delete(actual, g.Name)
	}
	return true
}

func (s scopeSnapshot) applied(edit RuleEdit) bool {
	return s.guard == edit.Guard && s.status.Enabled == edit.Enabled && sameNames(edit.Apps, s.status.Apps) &&
		len(edit.Groups) == len(s.groups) && validateChoices(edit.Apps, edit.Groups, byGroupName(s.groups)) == nil
}

func detailRow(ctx context.Context, client *http.Client, base, token string, id int) (json.RawMessage, error) {
	endpoint := rulesPath + "/" + strconv.Itoa(id)
	raw, err := getAt(ctx, client, base+endpoint, token)
	if err != nil {
		return nil, fmt.Errorf("iKuai GET %s: %w", endpoint, err)
	}
	var detail struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &detail) != nil || len(detail.Data) == 0 {
		return nil, fmt.Errorf("iKuai GET %s HTTP 200: missing rule detail", endpoint)
	}
	if detail.Data[0] == '{' {
		return detail.Data, nil
	}
	var rows []json.RawMessage
	if json.Unmarshal(detail.Data, &rows) != nil || len(rows) != 1 {
		return nil, fmt.Errorf("iKuai GET %s HTTP 200: expected exactly one rule", endpoint)
	}
	return rows[0], nil
}

// Preserve every reviewed non-protocol field. Routers return empty selectors
// as {} or [], but the PUT endpoint needs arrays for both custom and object.
func ruleFields(raw json.RawMessage) (map[string]json.RawMessage, string, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, "", errors.New("iKuai L7 HTTP 200: malformed detail")
	}
	delete(fields, "id")
	delete(fields, "ref_count")
	delete(fields, "app_proto")
	for _, key := range []string{"src_addr", "dst_addr", "time"} {
		var selector nativeSelector
		if json.Unmarshal(fields[key], &selector) != nil {
			return nil, "", errors.New("iKuai L7 HTTP 200: invalid selector")
		}
		if nativeEmpty(selector.Custom) {
			selector.Custom = json.RawMessage("[]")
		}
		if nativeEmpty(selector.Object) {
			selector.Object = json.RawMessage("[]")
		}
		encoded, err := json.Marshal(selector)
		if err != nil {
			return nil, "", err
		}
		fields[key] = encoded
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, "", err
	}
	guard, err := nativeFingerprint(body)
	return fields, guard, err
}

type ruleEditor struct {
	client      *http.Client
	base, token string
}

func newRuleEditor(cfg Config, roots *x509.CertPool) (ruleEditor, error) {
	client, base, err := gatewayClient(cfg, roots)
	return ruleEditor{client: client, base: base, token: cfg.Token}, err
}

// Read the complete inventory and the single-rule endpoint before accepting
// any editable payload. Neither endpoint alone can authorize this write.
func (e ruleEditor) inspect(ctx context.Context, rule NativeRule) (scopeSnapshot, map[string]ProtocolGroup, error) {
	live, err := protocolGroups(ctx, e.client, e.base, e.token)
	if err != nil {
		return scopeSnapshot{}, nil, err
	}
	status, err := readNative(ctx, e.client, e.base, e.token, rule)
	if err != nil {
		return scopeSnapshot{}, nil, err
	}
	raw, err := detailRow(ctx, e.client, e.base, e.token, rule.ID)
	if err != nil {
		return scopeSnapshot{}, nil, err
	}
	rule.Fingerprint = status.Fingerprint
	detail, err := checkedNativeRule(raw, rule)
	if err != nil || status.Enabled != detail.Enabled {
		return scopeSnapshot{}, nil, errors.New("iKuai L7 HTTP 200: rule detail and inventory differ")
	}
	fields, guard, err := ruleFields(raw)
	if err != nil {
		return scopeSnapshot{}, nil, err
	}
	var row nativeRow
	if json.Unmarshal(raw, &row) != nil {
		return scopeSnapshot{}, nil, errors.New("iKuai L7 HTTP 200: invalid application selector")
	}
	refs, err := nativeList[nativeGroup](row.Protocols.Object)
	if err != nil {
		return scopeSnapshot{}, nil, err
	}
	index := byGroupName(live)
	var selected []ProtocolGroup
	for _, ref := range refs {
		group, ok := index[ref.Name]
		if !ok || ref.ID != "PROTOGP"+strconv.Itoa(group.ID) {
			return scopeSnapshot{}, nil, errors.New("iKuai L7 group reference differs from the live group table")
		}
		selected = append(selected, group)
	}
	return scopeSnapshot{status: status, fields: fields, guard: guard, groups: selected}, index, nil
}

// PrepareRuleEdit verifies the reviewed rule and current group memberships.
// Persist the returned entry before calling ApplyRuleEdit.
func PrepareRuleEdit(ctx context.Context, cfg Config, rule NativeRule, prior []Group, apps []string, groups []ProtocolGroup) (RuleEdit, error) {
	e, err := newRuleEditor(cfg, nil)
	if err != nil {
		return RuleEdit{}, err
	}
	defer e.client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return e.prepare(ctx, rule, prior, apps, groups)
}

func (e ruleEditor) prepare(ctx context.Context, rule NativeRule, prior []Group, apps []string, groups []ProtocolGroup) (RuleEdit, error) {
	if len(rule.Fingerprint) != sha256.Size*2 {
		return RuleEdit{}, errors.New("a reviewed iKuai rule fingerprint is required")
	}
	current, live, err := e.inspect(ctx, rule)
	if err != nil {
		return RuleEdit{}, err
	}
	edit := RuleEdit{Rule: rule, Enabled: current.status.Enabled, Guard: current.guard, PriorGroups: prior, Apps: apps, Groups: groups}
	if !current.original(edit) {
		return RuleEdit{}, errors.New("iKuai L7 rule or its group membership changed before editing")
	}
	if err := validateChoices(apps, groups, live); err != nil {
		return RuleEdit{}, err
	}
	return edit, nil
}

// ReconcileRuleEdit is read-only. Re-pinning is permitted only for the
// intended selectors, an unchanged switch, and the same non-scope fields.
func ReconcileRuleEdit(ctx context.Context, cfg Config, edit RuleEdit) (RuleStatus, error) {
	e, err := newRuleEditor(cfg, nil)
	if err != nil {
		return RuleStatus{}, err
	}
	defer e.client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return e.reconcile(ctx, edit)
}

func (e ruleEditor) reconcile(ctx context.Context, edit RuleEdit) (RuleStatus, error) {
	if len(edit.Rule.Fingerprint) != sha256.Size*2 || len(edit.Guard) != sha256.Size*2 {
		return RuleStatus{}, errors.New("invalid pending iKuai L7 binding")
	}
	target := NativeRule{ID: edit.Rule.ID, MAC: edit.Rule.MAC}
	current, _, err := e.inspect(ctx, target)
	if err != nil {
		return RuleStatus{}, err
	}
	if current.applied(edit) {
		return current.status, nil
	}
	if current.original(edit) {
		return current.status, ErrRuleUnchanged
	}
	return RuleStatus{}, errors.New("iKuai L7 HTTP 200: readback differs from both reviewed scopes")
}

// ApplyRuleEdit never replays a PUT. A lost response can be resolved only
// by a new, authenticated read of the intended rule and its group table.
func ApplyRuleEdit(ctx context.Context, cfg Config, edit RuleEdit) (RuleStatus, error) {
	e, err := newRuleEditor(cfg, nil)
	if err != nil {
		return RuleStatus{}, err
	}
	defer e.client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return e.apply(ctx, edit)
}

func (e ruleEditor) apply(ctx context.Context, edit RuleEdit) (RuleStatus, error) {
	if len(edit.Rule.Fingerprint) != sha256.Size*2 {
		return RuleStatus{}, errors.New("a reviewed iKuai rule fingerprint is required")
	}
	current, live, err := e.inspect(ctx, edit.Rule)
	if err != nil {
		return RuleStatus{}, errors.Join(ErrRulePreflight, err)
	}
	if !current.original(edit) {
		return RuleStatus{}, errors.Join(ErrRulePreflight, errors.New("iKuai L7 preflight: original binding or state changed"))
	}
	if err := validateChoices(edit.Apps, edit.Groups, live); err != nil {
		return RuleStatus{}, errors.Join(ErrRulePreflight, err)
	}
	if current.applied(edit) {
		return current.status, nil
	}
	refs := make([]nativeGroup, 0, len(edit.Groups))
	for _, g := range edit.Groups {
		refs = append(refs, nativeGroup{ID: "PROTOGP" + strconv.Itoa(g.ID), Name: g.Name, Type: 5})
	}
	selector, err := json.Marshal(struct {
		Custom []string      `json:"custom"`
		Object []nativeGroup `json:"object"`
	}{append([]string{}, edit.Apps...), refs})
	if err != nil {
		return RuleStatus{}, err
	}
	current.fields["app_proto"] = selector
	body, err := json.Marshal(current.fields)
	if err != nil {
		return RuleStatus{}, err
	}
	path := rulesPath + "/" + strconv.Itoa(edit.Rule.ID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, e.base+path, bytes.NewReader(body))
	if err != nil {
		return RuleStatus{}, errors.New("invalid iKuai L7 update request")
	}
	// Prevent transparent transport replays. Only GET may establish the receipt.
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	_, _, writeErr := fetch(e.client, req)
	if writeErr != nil {
		slog.WarnContext(ctx, "checking iKuai L7 update after failed response", "path", path, "error", writeErr)
		writeErr = fmt.Errorf("iKuai PUT %s: %w", path, writeErr)
	}
	after, err := e.reconcile(ctx, edit)
	if err != nil {
		// ErrRuleUnchanged carries the verified original pin and selectors.
		// The caller needs them to clear the pending edit without losing the binding.
		return after, errors.Join(err, writeErr)
	}
	return after, nil
}
