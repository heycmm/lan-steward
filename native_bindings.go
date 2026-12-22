package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"unicode"

	"lansteward/internal/ikuai"
	"lansteward/internal/quota"
)

// The read-only binding is provisioned separately from both router credentials
// and editable quotas. It must never refer to a local forwarding client.
type nativeBinding struct {
	Session             *sessionConfig   `json:"session,omitempty"`
	ReportWindowSeconds int64            `json:"report_window_seconds,omitempty"`
	Client              string           `json:"client"`
	ID                  string           `json:"policy_id"`
	Rule                ikuai.NativeRule `json:"rule"`
	Groups              []ikuai.Group    `json:"groups"`
}

func (s *service) bindNative(path string) error {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	bindings, err := s.nativeBindings(b)
	if err != nil {
		return err
	}
	cfg, err := sourceConfig()
	if err != nil {
		return err
	}
	reader, err := ikuai.NewActivityReader(cfg)
	if err != nil {
		return err
	}
	timers := make([]*nativeTimer, 0, len(bindings))
	for _, binding := range bindings {
		timer := &nativeTimer{
			anchor:        binding.Rule.Fingerprint,
			nativeBinding: binding,
			view:          nativeStatus{RuleID: binding.Rule.ID, Status: "正在核对爱快规则", Groups: []string{}, Protocols: []string{}},
		}
		if err := timer.loadRuleSelection(); err != nil {
			reader.Close()
			return err
		}
		timers = append(timers, timer)
	}
	s.router = &nativeSource{cfg: cfg, reader: reader}
	s.native = timers
	// Only the management API sees the union. Resolver, kernel and meter
	// retain the original forwarding configuration passed to start.
	s.cfg.Clients = append(s.nativeClients(), s.cfg.Clients...)
	return nil
}

// Accept the original single-device file or a batch. Validate the full batch
// before any reader starts so one identity cannot operate another switch.
func (s *service) nativeBindings(data []byte) ([]nativeBinding, error) {
	var bindings []nativeBinding
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		data = append(append([]byte{'['}, trimmed...), ']')
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&bindings) != nil || decoder.Decode(new(any)) != io.EOF || len(bindings) == 0 || len(bindings) > 256 {
		return nil, errors.New("invalid iKuai timer binding list")
	}
	ids, clients, macs, rules := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[int]bool{}
	lan := netip.MustParsePrefix(s.cfg.Address)
	for i, b := range bindings {
		if err := b.Session.validate(); err != nil {
			return nil, err
		}
		if b.ReportWindowSeconds < 0 || b.ReportWindowSeconds > 300 || b.ID == "" || b.Rule.ID <= 0 || !hexFingerprint(b.Rule.Fingerprint) {
			return nil, errors.New("invalid iKuai timer binding")
		}
		ip, err := netip.ParseAddr(b.Client)
		if err != nil || !ip.Is4() || !lan.Contains(ip) || ip == lan.Addr() || b.Client == s.cfg.Router || b.Client == s.cfg.Upstream || !lan.Contains(ip.Prev()) || !lan.Contains(ip.Next()) || slices.Contains(s.cfg.Clients, b.Client) {
			return nil, errors.New("iKuai timer requires a separate LAN client outside the local forwarding list")
		}
		mac, err := net.ParseMAC(b.Rule.MAC)
		if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
			return nil, errors.New("invalid iKuai timer device identity")
		}
		if ids[b.ID] || clients[b.Client] || macs[mac.String()] || rules[b.Rule.ID] {
			return nil, errors.New("duplicate iKuai timer policy, device, address or rule")
		}
		groups := make([]ikuai.Group, 0, len(b.Groups))
		groupNames := map[string]bool{}
		for _, g := range b.Groups {
			name := strings.TrimSpace(g.Name)
			if name == "" || name != g.Name || strings.IndexFunc(name, unicode.IsControl) >= 0 || groupNames[name] {
				return nil, errors.New("invalid or duplicate iKuai protocol group binding")
			}
			seen := map[string]bool{}
			members := make([]string, 0, len(g.Members))
			for _, member := range g.Members {
				trimmed := strings.TrimSpace(member)
				if trimmed == "" || strings.IndexFunc(trimmed, unicode.IsControl) >= 0 || seen[trimmed] {
					return nil, errors.New("invalid or duplicate iKuai protocol group member")
				}
				seen[trimmed] = true
				members = append(members, trimmed)
			}
			groupNames[name] = true
			groups = append(groups, ikuai.Group{Name: name, Members: members})
		}
		ids[b.ID], clients[b.Client], macs[mac.String()], rules[b.Rule.ID] = true, true, true, true
		bindings[i].Rule.MAC = mac.String()
		bindings[i].Groups = groups
	}
	return bindings, nil
}

func hexFingerprint(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (s *service) nativeClients() []string {
	clients := make([]string, 0, len(s.native))
	for _, n := range s.native {
		clients = append(clients, n.Client)
	}
	return clients
}

func (s *service) nativeClient(client string) bool {
	return slices.ContainsFunc(s.native, func(n *nativeTimer) bool { return n.Client == client })
}

func (s *service) timerFor(id string) *nativeTimer {
	for _, n := range s.native {
		if n.ID == id {
			return n
		}
	}
	return nil
}

func (s *service) isNative(id string) bool { return s.timerFor(id) != nil }

func (s *service) validateNative(items []allowance) error {
	if len(s.native) == 0 {
		return nil
	}
	found := make(map[string]bool, len(s.native))
	for _, a := range items {
		if n := s.timerFor(a.Policy.ID); n != nil {
			if n.Session != nil && n.Session.Mode == sessionEnforce && a.Policy.Clock != quota.ClockTraffic {
				return errors.New("会话计时仅支持活跃流量模式")
			}
			if n.ReportWindowSeconds > 0 && a.Policy.VideoApp != "" {
				return errors.New("不可同时启用爱快批量计时和单应用连续观看估算")
			}
			if found[n.ID] || !slices.Equal(a.Policy.Clients, []string{n.Client}) || a.MAC != "" && a.MAC != n.Rule.MAC {
				return errors.New("爱快计时绑定与配额设备不符")
			}
			found[n.ID] = true
		} else if slices.ContainsFunc(a.Policy.Clients, s.nativeClient) {
			return errors.New("爱快设备不可再加入本地配额")
		}
	}
	if len(found) != len(s.native) {
		return errors.New("缺少绑定的爱快配额")
	}
	return nil
}

func (s *service) localQuotas(items []allowance) []allowance {
	if len(s.native) == 0 {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(a allowance) bool { return s.isNative(a.Policy.ID) })
}

func (n *nativeTimer) position(q *usageState) int {
	return slices.IndexFunc(q.items, func(a allowance) bool { return a.Policy.ID == n.ID })
}
