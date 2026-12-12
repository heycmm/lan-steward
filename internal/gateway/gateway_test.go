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

func TestUnsafePlans(t *testing.T) {
	for _, cfg := range []Config{
		{"lo", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.4"}},
		{"eth0';id", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.4"}},
		{"eth0", "192.0.2.0/24", "192.0.2.3", []string{"192.0.2.4"}},
		{"eth0", "192.0.2.9/24", "192.0.2.9", []string{"192.0.2.4"}},
		{"eth0", "192.0.2.9/24", "198.51.100.2", []string{"192.0.2.4"}},
		{"eth0", "192.0.2.9/24", "192.0.2.3", nil},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.3"}},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.9"}},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.255"}},
		{"eth0", "192.0.2.9/24", "192.0.2.3", []string{"192.0.2.4", "192.0.2.4"}},
	} {
		if script, err := Script(cfg); err == nil || script != "" {
			t.Error("rendered an unsafe gateway config")
		}
	}
}
