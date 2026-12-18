package ikuai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// NativeRule pins an existing router-owned, single-device L7 drop rule.
// Only ReadRule may omit the fingerprint, to enroll a reviewed rule.
type NativeRule struct {
	ID          int    `json:"id"`
	MAC         string `json:"mac"`
	Fingerprint string `json:"fingerprint"`
}

// RuleStatus reports configuration, not whether the device has stopped playback.
// Groups are references; the fingerprint does not freeze their external members.
type RuleStatus struct {
	Enabled     bool     `json:"enabled"`
	Fingerprint string   `json:"fingerprint"`
	Apps        []string `json:"apps"`
	Groups      []string `json:"groups"`
}

type nativeSelector struct {
	Custom json.RawMessage `json:"custom"`
	Object json.RawMessage `json:"object"`
}

type nativeWindow struct {
	Type     string `json:"type"`
	Weekdays string `json:"weekdays"`
	Start    string `json:"start_time"`
	End      string `json:"end_time"`
	Comment  string `json:"comment"`
}

type nativeGroup struct {
	ID   string `json:"gid"`
	Type int    `json:"type"`
	Name string `json:"gp_name"`
}

type nativeRow struct {
	ID        int             `json:"id"`
	Name      string          `json:"tagname"`
	Comment   string          `json:"comment"`
	Priority  *int            `json:"prio"`
	Action    string          `json:"action"`
	Enabled   string          `json:"enabled"`
	Source    nativeSelector  `json:"src_addr"`
	Target    nativeSelector  `json:"dst_addr"`
	Protocols nativeSelector  `json:"app_proto"`
	Time      nativeSelector  `json:"time"`
	RefCount  json.RawMessage `json:"ref_count"`
}

// The router represents empty selector lists as either {} or []. Omitted and
// null selectors cannot establish scope and must never be treated as empty.
func nativeList[T any](raw json.RawMessage) ([]T, error) {
	raw = bytes.TrimSpace(raw)
	if bytes.Equal(raw, []byte("{}")) {
		return []T{}, nil
	}
	var items []T
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&items) != nil || items == nil {
		return nil, errors.New("missing or malformed iKuai selector")
	}
	return items, nil
}

func nativeEmpty(raw json.RawMessage) bool {
	values, err := nativeList[json.RawMessage](raw)
	return err == nil && len(values) == 0
}

func nativeMAC(value string) string {
	mac, err := net.ParseMAC(value)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return ""
	}
	return mac.String()
}

func nativeProtocols(selector nativeSelector) ([]string, []string, error) {
	apps, err := nativeList[string](selector.Custom)
	if err != nil {
		return nil, nil, err
	}
	groups, err := nativeList[nativeGroup](selector.Object)
	if err != nil {
		return nil, nil, err
	}
	if len(groups)+len(apps) == 0 {
		return nil, nil, errors.New("iKuai application scope is empty")
	}
	appNames, err := names(apps)
	if err != nil || len(appNames) != len(apps) {
		return nil, nil, errors.New("invalid or duplicate iKuai application")
	}
	groupNames := make([]string, 0, len(groups))
	seen := make(map[string]bool)
	for _, g := range groups {
		n, err := strconv.Atoi(strings.TrimPrefix(g.ID, "PROTOGP"))
		if err != nil || n <= 0 || g.ID != "PROTOGP"+strconv.Itoa(n) || g.Type != 5 || seen[g.ID] {
			return nil, nil, errors.New("invalid iKuai application group reference")
		}
		seen[g.ID] = true
		groupNames = append(groupNames, g.Name)
	}
	checked, err := names(groupNames)
	if err != nil || len(checked) != len(groupNames) {
		return nil, nil, errors.New("invalid or duplicate iKuai application group")
	}
	return appNames, checked, nil
}

// Fingerprint = lowercase SHA-256 of Go JSON with recursively sorted object
// keys. Only the top-level enabled switch and volatile ref_count are omitted.
// Preserve selector order, exact text, and the router's [] versus {} shapes.
func nativeFingerprint(raw json.RawMessage) (string, error) {
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&object) != nil || object == nil {
		return "", errors.New("invalid iKuai rule document")
	}
	delete(object, "enabled")
	delete(object, "ref_count")
	data, err := json.Marshal(object)
	if err != nil {
		return "", errors.New("could not canonicalize iKuai rule")
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func checkedNativeRule(raw json.RawMessage, rule NativeRule) (RuleStatus, error) {
	var row nativeRow
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&row) != nil || row.ID != rule.ID || row.Action != "drop" ||
		strings.TrimSpace(row.Name) == "" || row.Priority == nil || *row.Priority < 0 || *row.Priority > 63 ||
		(row.Enabled != "yes" && row.Enabled != "no") {
		return RuleStatus{}, errors.New("invalid iKuai L7 drop rule or unknown scope fields")
	}
	macs, err := nativeList[string](row.Source.Custom)
	if err != nil || len(macs) != 1 || nativeMAC(macs[0]) != nativeMAC(rule.MAC) ||
		!nativeEmpty(row.Source.Object) || !nativeEmpty(row.Target.Custom) || !nativeEmpty(row.Target.Object) {
		return RuleStatus{}, errors.New("iKuai L7 rule must have exactly the bound device MAC and no destination filter")
	}
	windows, err := nativeList[nativeWindow](row.Time.Custom)
	if err != nil || len(windows) != 1 || windows[0].Type != "weekly" ||
		windows[0].Weekdays != "1234567" || windows[0].Start != "00:00" || windows[0].End != "23:59" ||
		!nativeEmpty(row.Time.Object) {
		return RuleStatus{}, errors.New("iKuai L7 rule must have a single all-week full-day time window")
	}
	apps, groups, err := nativeProtocols(row.Protocols)
	if err != nil {
		return RuleStatus{}, err
	}
	fingerprint, err := nativeFingerprint(raw)
	if err != nil {
		return RuleStatus{}, err
	}
	if rule.Fingerprint != "" && rule.Fingerprint != fingerprint {
		return RuleStatus{}, errors.New("iKuai L7 rule fingerprint changed; review the binding")
	}
	return RuleStatus{Enabled: row.Enabled == "yes", Fingerprint: fingerprint, Apps: apps, Groups: groups}, nil
}

func readNative(ctx context.Context, client *http.Client, base, token string, rule NativeRule) (RuleStatus, error) {
	if rule.ID <= 0 || nativeMAC(rule.MAC) == "" {
		return RuleStatus{}, errors.New("invalid iKuai rule ID or device MAC")
	}
	rows, err := templateRows(ctx, client, base, token, rulesPath, "total", "data")
	if err != nil {
		return RuleStatus{}, err
	}
	var selected json.RawMessage
	seen := make(map[int]bool, len(rows))
	for _, raw := range rows {
		var key struct {
			ID int `json:"id"`
		}
		if json.Unmarshal(raw, &key) != nil || key.ID <= 0 || seen[key.ID] {
			return RuleStatus{}, errors.New("invalid or repeated iKuai L7 rule ID")
		}
		seen[key.ID] = true
		if key.ID == rule.ID {
			selected = raw
		}
	}
	if selected == nil {
		return RuleStatus{}, errors.New("bound iKuai L7 rule was not found")
	}
	return checkedNativeRule(selected, rule)
}

// ReadRule reads the complete rule inventory and validates the exact bound row.
func ReadRule(ctx context.Context, cfg Config, rule NativeRule) (RuleStatus, error) {
	client, base, err := gatewayClient(cfg, nil)
	if err != nil {
		return RuleStatus{}, err
	}
	defer client.CloseIdleConnections()
	return readNative(ctx, client, base, cfg.Token, rule)
}

// SetRule changes only enabled on an enrolled row. The v4 API offers no atomic
// compare-and-swap, so every attempt uses a fresh preflight and a verified GET.
func SetRule(ctx context.Context, cfg Config, rule NativeRule, enabled bool) (RuleStatus, error) {
	return setRule(ctx, cfg, rule, enabled, nil)
}

func setRule(ctx context.Context, cfg Config, rule NativeRule, enabled bool, roots *x509.CertPool) (RuleStatus, error) {
	if len(rule.Fingerprint) != sha256.Size*2 {
		return RuleStatus{}, errors.New("a reviewed iKuai L7 fingerprint is required")
	}
	client, base, err := gatewayClient(cfg, roots)
	if err != nil {
		return RuleStatus{}, err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	current, err := readNative(ctx, client, base, cfg.Token, rule)
	if err != nil || current.Enabled == enabled {
		return current, err
	}
	body := `{"enabled":"no"}`
	if enabled {
		body = `{"enabled":"yes"}`
	}
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPatch, base+rulesPath+"/"+strconv.Itoa(rule.ID), strings.NewReader(body))
		if err != nil {
			return RuleStatus{}, errors.New("invalid iKuai L7 PATCH request")
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")
		_, retryable, patchErr := fetch(client, req)
		if patchErr != nil && retryable && attempt < 3 {
			slog.WarnContext(ctx, "checking iKuai L7 state before retry", "attempt", attempt, "error", patchErr)
			select {
			case <-ctx.Done():
				return RuleStatus{}, ctx.Err()
			case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
			}
		}
		// A timeout can occur after the router committed a change. Never replay
		// a PATCH unless a fresh read confirms the same scope and old state.
		current, err = readNative(ctx, client, base, cfg.Token, rule)
		if patchErr != nil && !retryable {
			return RuleStatus{}, errors.Join(fmt.Errorf("iKuai L7 PATCH: %w", patchErr), err)
		}
		if err != nil {
			return RuleStatus{}, fmt.Errorf("iKuai L7 readback: %w", err)
		}
		if current.Enabled == enabled {
			return current, nil
		}
		if patchErr == nil {
			return RuleStatus{}, errors.New("iKuai L7 PATCH HTTP 200: switch state not confirmed by readback")
		}
		if attempt >= 3 {
			return RuleStatus{}, fmt.Errorf("iKuai L7 PATCH: %w", patchErr)
		}
	}
}
