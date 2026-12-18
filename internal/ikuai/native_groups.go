package ikuai

import (
	"context"
	"crypto/x509"
	"errors"
	"slices"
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
