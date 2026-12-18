package ikuai

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
)

const (
	groupsPath = "/api/v4.0/proto-objects"
	rulesPath  = "/api/v4.0/security/app-protocols/professional/rules"
)

var errInconsistentTotals = errors.New("inconsistent totals")

// PolicyTemplates is a local comparison snapshot. It has no device or time selectors.
type PolicyTemplates struct {
	Groups []Group      `json:"groups"`
	Legacy []LegacyRule `json:"legacy"`
}

type Group struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

type LegacyRule struct {
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Apps    []string `json:"apps"`
	Groups  []string `json:"groups"`
}

// Templates reads both tables without changing or activating any router rule.
func Templates(ctx context.Context, cfg Config) (PolicyTemplates, error) {
	return templates(ctx, cfg, nil)
}

func templates(ctx context.Context, cfg Config, roots *x509.CertPool) (PolicyTemplates, error) {
	client, base, err := gatewayClient(cfg, roots)
	if err != nil {
		return PolicyTemplates{}, err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	groupRows, err := templateRows(ctx, client, base, cfg.Token, groupsPath, "proto_total", "proto_data")
	if err != nil {
		return PolicyTemplates{}, err
	}
	groups, err := decodeGroups(groupRows)
	if err != nil {
		return PolicyTemplates{}, err
	}
	ruleRows, err := templateRows(ctx, client, base, cfg.Token, rulesPath, "total", "data")
	if err != nil {
		return PolicyTemplates{}, err
	}
	rules, err := decodeRules(ruleRows)
	if err != nil {
		return PolicyTemplates{}, err
	}
	return PolicyTemplates{Groups: groups, Legacy: rules}, nil
}

// Count every row before filtering. Never publish a snapshot from a truncated table.
func templateRows(ctx context.Context, client *http.Client, base, token, path, countKey, rowsKey string) ([]json.RawMessage, error) {
	var rows []json.RawMessage
	expected, remaining := -1, 4<<20
	for page := 1; page <= maxPages; page++ {
		raw, err := getResults(ctx, client, base+path, token, page)
		if err != nil {
			return nil, fmt.Errorf("iKuai GET %s page %d limit %d: %w", path, page, pageSize, err)
		}
		remaining -= len(raw)
		if remaining < 0 {
			return nil, fmt.Errorf("iKuai %s page %d HTTP 200: table exceeds 4 MiB", path, page)
		}
		var fields map[string]json.RawMessage
		var total *int
		var part []json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields[countKey], &total) != nil || total == nil || *total < 0 || *total > maxPages*pageSize {
			return nil, fmt.Errorf("iKuai %s page %d HTTP 200: invalid %s", path, page, countKey)
		}
		if page == 1 {
			expected = *total
		}
		if field, ok := fields[rowsKey]; ok && json.Unmarshal(field, &part) != nil {
			return nil, fmt.Errorf("iKuai %s page %d HTTP 200: invalid %s", path, page, rowsKey)
		}
		if expected != *total || len(part) > pageSize || len(rows)+len(part) > expected || expected > 0 && len(part) == 0 {
			return nil, fmt.Errorf("iKuai %s page %d HTTP 200: %w, expected %d, reported %d, read %d", path, page, errInconsistentTotals, expected, *total, len(rows)+len(part))
		}
		rows = append(rows, part...)
		if len(rows) == expected {
			return rows, nil
		}
	}
	return nil, fmt.Errorf("iKuai %s incomplete snapshot: read %d of %d", path, len(rows), expected)
}

func names(input []string) ([]string, error) {
	out := make([]string, 0, len(input))
	seen := make(map[string]bool)
	for _, v := range input {
		name := strings.TrimSpace(v)
		if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil, errors.New("empty or invalid protocol name")
		}
		if !seen[name] {
			out = append(out, name)
			seen[name] = true
		}
	}
	return out, nil
}

func decodeGroups(rows []json.RawMessage) ([]Group, error) {
	out := make([]Group, 0, len(rows))
	seen := make(map[string]bool)
	for i, raw := range rows {
		var row struct {
			Name   string `json:"group_name"`
			Values []struct {
				Proto string `json:"proto"`
			} `json:"group_value"`
		}
		if json.Unmarshal(raw, &row) != nil {
			return nil, fmt.Errorf("iKuai groups HTTP 200: invalid group row %d", i+1)
		}
		name := strings.TrimSpace(row.Name)
		if name == "" || seen[name] || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("iKuai groups HTTP 200: invalid or duplicate group name in row %d", i+1)
		}
		seen[name] = true
		list := make([]string, 0, len(row.Values))
		for _, v := range row.Values {
			list = append(list, v.Proto)
		}
		members, err := names(list)
		if err != nil {
			return nil, fmt.Errorf("iKuai groups HTTP 200 row %d: %w", i+1, err)
		}
		out = append(out, Group{Name: name, Members: members})
	}
	return out, nil
}

func decodeRules(rows []json.RawMessage) ([]LegacyRule, error) {
	out := make([]LegacyRule, 0, len(rows))
	seen := make(map[int64]bool)
	for i, raw := range rows {
		var row struct {
			ID        *int64          `json:"id"`
			Action    string          `json:"action"`
			Name      string          `json:"tagname"`
			Enabled   string          `json:"enabled"`
			Protocols json.RawMessage `json:"app_proto"`
		}
		if json.Unmarshal(raw, &row) != nil || row.Action == "" {
			return nil, fmt.Errorf("iKuai rules HTTP 200: invalid rule row %d", i+1)
		}
		if row.ID != nil {
			if *row.ID < 0 || seen[*row.ID] {
				return nil, fmt.Errorf("iKuai rules HTTP 200: duplicate or invalid rule ID in row %d", i+1)
			}
			seen[*row.ID] = true
		}
		if row.Action != "drop" {
			continue
		}
		var protocols struct {
			Custom  []string `json:"custom"`
			Objects []struct {
				Name string `json:"gp_name"`
			} `json:"object"`
		}
		if len(row.Protocols) == 0 {
			continue
		}
		if json.Unmarshal(row.Protocols, &protocols) != nil {
			return nil, fmt.Errorf("iKuai rules HTTP 200: invalid app_proto in row %d", i+1)
		}
		if len(protocols.Custom)+len(protocols.Objects) == 0 {
			continue
		}
		name := strings.TrimSpace(row.Name)
		if row.Enabled != "yes" && row.Enabled != "no" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("iKuai rules HTTP 200: invalid drop rule in row %d", i+1)
		}
		apps, err := names(protocols.Custom)
		if err != nil {
			return nil, fmt.Errorf("iKuai rules HTTP 200 row %d: %w", i+1, err)
		}
		list := make([]string, 0, len(protocols.Objects))
		for _, v := range protocols.Objects {
			list = append(list, v.Name)
		}
		groups, err := names(list)
		if err != nil {
			return nil, fmt.Errorf("iKuai rules HTTP 200 row %d: %w", i+1, err)
		}
		out = append(out, LegacyRule{Name: name, Enabled: row.Enabled == "yes", Apps: apps, Groups: groups})
	}
	return out, nil
}
