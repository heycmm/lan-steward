package ikuai

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// VerifyGroups checks only the named protocol groups, without reading or
// modifying application rules. Order, comments and duplicate members do not
// change membership. Protocol names remain case-sensitive.
func VerifyGroups(ctx context.Context, cfg Config, groups []Group) error {
	return verifyGroups(ctx, cfg, groups, nil)
}

func verifyGroups(ctx context.Context, cfg Config, groups []Group, roots *x509.CertPool) error {
	if len(groups) == 0 {
		return nil
	}
	want := make(map[string][]string, len(groups))
	for _, group := range groups {
		name := strings.TrimSpace(group.Name)
		members, err := names(group.Members)
		if _, duplicate := want[name]; duplicate || name == "" || err != nil {
			return errors.New("invalid or duplicate iKuai protocol group binding")
		}
		slices.Sort(members)
		want[name] = members
	}

	client, base, err := gatewayClient(cfg, roots)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rows, err := templateRows(ctx, client, base, cfg.Token, groupsPath, "proto_total", "proto_data")
	if err != nil {
		return err
	}
	current, err := decodeGroups(rows)
	if err != nil {
		return err
	}
	for _, group := range current {
		members, bound := want[group.Name]
		if !bound {
			continue
		}
		slices.Sort(group.Members)
		if !slices.Equal(members, group.Members) {
			return errors.New("iKuai protocol group membership changed; review the binding")
		}
		delete(want, group.Name)
	}
	if len(want) > 0 {
		return errors.New("bound iKuai protocol group missing; review the binding")
	}
	return nil
}

// ProtocolGroup includes the router ID needed to write an L7 selector.
// The name alone is insufficient if a group was deleted and recreated.
type ProtocolGroup struct {
	ID      int      `json:"id"`
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

func ReadProtocolGroups(ctx context.Context, cfg Config) ([]ProtocolGroup, error) {
	client, base, err := gatewayClient(cfg, nil)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return protocolGroups(ctx, client, base, cfg.Token)
}

func protocolGroups(ctx context.Context, client *http.Client, base, token string) ([]ProtocolGroup, error) {
	rows, err := templateRows(ctx, client, base, token, groupsPath, "proto_total", "proto_data")
	if err != nil {
		return nil, err
	}
	groups, err := decodeGroups(rows)
	if err != nil {
		return nil, err
	}
	result := make([]ProtocolGroup, 0, len(rows))
	seen := make(map[int]bool, len(rows))
	for i, raw := range rows {
		var meta struct {
			ID json.Number `json:"id"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			return nil, fmt.Errorf("iKuai groups HTTP 200: invalid ID on row %d", i+1)
		}
		id, err := strconv.Atoi(meta.ID.String())
		if err != nil || id <= 0 || seen[id] {
			return nil, fmt.Errorf("iKuai groups HTTP 200: invalid or repeated ID on row %d", i+1)
		}
		seen[id] = true
		result = append(result, ProtocolGroup{ID: id, Name: groups[i].Name, Members: groups[i].Members})
	}
	return result, nil
}
