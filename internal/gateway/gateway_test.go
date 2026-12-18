package gateway

import (
	"os/exec"
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	c := Config{Interface: "eth0.20", Address: "192.0.2.9/24", Upstream: "192.0.2.3", Clients: []string{"192.0.2.4", "192.0.2.5"}}
	sh, err := Script(c)
	if err != nil {
		t.Fatal(err)
	}
	parser := exec.Command("sh", "-n")
	parser.Stdin = strings.NewReader(sh)
	if output, err := parser.CombinedOutput(); err != nil {
		t.Fatalf("invalid shell syntax: %s (%v)", output, err)
	}
	for _, token := range []string{"@TAG@", "@ADDRESS@", "@CLIENTS@", "@IFACE@", "@UPSTREAM@", "@LAN@", "@CIDR@", "flush ruleset", "route replace"} {
		if strings.Contains(sh, token) {
			t.Fatalf("unexpected text in generated script: %s", token)
		}
	}
	for _, token := range []string{
		"192.0.2.4, 192.0.2.5", "ip daddr != 192.0.2.0/24", "udp dport 53", "tcp dport 53",
		"container-up) container_up", `require_sysctl "$iface/forwarding" 1`,
		"require_sysctl all/send_redirects 0", `require_sysctl "$iface/send_redirects" 0`,
	} {
		if !strings.Contains(sh, token) {
			t.Fatalf("missing %s", token)
		}
	}
}

func TestForwardingWithoutManagedClients(t *testing.T) {
	c := Config{Interface: "eth0", Address: "192.0.2.34/24", Upstream: "192.0.2.3", Clients: []string{}, LANAccess: true, Router: "192.0.2.2"}
	plan, err := Script(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{
		"add set ip lan_steward clients { type ipv4_addr; }",
		"elements = { 192.0.2.1, 192.0.2.4-192.0.2.33, 192.0.2.35-192.0.2.254 }",
		"ls_loop_guard", "ip saddr @lan_peers ip daddr $addr", "counter snat to $addr",
	} {
		if !strings.Contains(plan, rule) {
			t.Fatalf("missing %s", rule)
		}
	}
}

func TestRoutedClient(t *testing.T) {
	const phone = "192.168.255.3"
	c := Config{Interface: "eth0", Address: "192.0.2.9/24", Upstream: "192.0.2.3", Router: "192.0.2.2", RoutedClient: phone, Clients: []string{phone}}
	for _, shared := range []bool{false, true} {
		c.LANAccess = shared
		sh, err := Script(c)
		if err != nil {
			t.Fatal(err)
		}
		parser := exec.Command("sh", "-n")
		parser.Stdin = strings.NewReader(sh)
		if out, err := parser.CombinedOutput(); err != nil {
			t.Fatalf("invalid shell syntax: %s (%v)", out, err)
		}
		for _, clause := range []string{
			"routed='192.168.255.3'", "router='192.0.2.2'", "ip saddr $routed ether saddr != $router_mac counter drop",
			`route add "$routed/32" via "$router"`, `route del "$routed/32" via "$router"`,
			"ip saddr @clients udp dport 53", "ip saddr @clients tcp dport 53",
		} {
			if !strings.Contains(sh, clause) {
				t.Fatalf("missing routed client clause %q", clause)
			}
		}
		if strings.Contains(sh, "192.168.255.0/") || shared != strings.Contains(sh, "192.0.2.10-192.0.2.254, "+phone) {
			t.Fatal("routed host forwarding scope")
		}
	}
	for _, bad := range []struct {
		router, routed string
		clients        []string
	}{
		{c.Router, "", []string{phone}},
		{c.Router, phone, []string{"192.0.2.42"}},
		{c.Router, phone, []string{phone, "192.168.255.4"}},
		{c.Router, phone, []string{phone, phone}},
		{c.Router, "203.0.113.3", []string{"203.0.113.3"}},
		{c.Router, "192.168.255.0/24", []string{phone}},
		{c.Router, "192.0.2.42", []string{"192.0.2.42"}},
		{"", phone, []string{phone}},
		{c.Upstream, phone, []string{phone}},
		{phone, phone, []string{phone}},
		{c.Router, phone, []string{phone, c.Router}},
	} {
		c.LANAccess = false
		c.Router, c.RoutedClient, c.Clients = bad.router, bad.routed, bad.clients
		if _, err := Script(c); err == nil {
			t.Fatalf("accepted invalid routed config: %+v", bad)
		}
	}
}

func TestUnsafePlans(t *testing.T) {
	for _, cfg := range []Config{
		{"lo", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.4"}, false, "", ""},
		{"eth0';id", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.4"}, false, "", ""},
		{"eth0", "192.0.2.0/24", "192.0.2.3", []string{"192.0.2.4"}, false, "", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.9", []string{"192.0.2.4"}, false, "", ""},
		{"eth0", "192.0.2.9/24", "198.51.100.2", []string{"192.0.2.4"}, false, "", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", nil, false, "", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{}, false, "192.0.2.2", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{}, true, "", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", nil, true, "192.0.2.2", ""},
		{"eth0", "192.0.2.1/30", "192.0.2.2", []string{}, true, "192.0.2.2", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.3"}, false, "", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.9"}, false, "", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.255"}, false, "", ""},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.4", "192.0.2.4"}, false, "", ""},
	} {
		if script, err := Script(cfg); err == nil || script != "" {
			t.Error("rendered an unsafe gateway config")
		}
	}
}
