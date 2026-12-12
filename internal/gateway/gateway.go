// Package gateway renders a read-only plan for a dedicated single-interface IPv4 gateway.
// The caller must review and run the generated script separately.
package gateway

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

type Config struct {
	Interface string
	Address   string
	Upstream  string
	Clients   []string
}

//go:embed gateway.sh
var script string

var interfaceName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

func usable(ip netip.Addr, subnet netip.Prefix) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || !subnet.Contains(ip) {
		return false
	}
	b := ip.As4()
	if b[0] == 0 || b[0] >= 224 {
		return false
	}
	// The first and last addresses belong to the network and broadcast.
	return subnet.Contains(ip.Prev()) && subnet.Contains(ip.Next())
}

func Validate(c Config) error {
	if !interfaceName.MatchString(c.Interface) || c.Interface == "lo" || c.Interface == "all" || c.Interface == "default" {
		return errors.New("gateway requires a valid Linux LAN interface")
	}
	subnet, err := netip.ParsePrefix(c.Address)
	if err != nil || subnet.Bits() < 1 || subnet.Bits() > 30 || !usable(subnet.Addr(), subnet) {
		return errors.New("gateway requires a usable IPv4 host address with LAN prefix")
	}
	upstream, err := netip.ParseAddr(c.Upstream)
	if err != nil || !usable(upstream, subnet) || upstream == subnet.Addr() {
		return errors.New("upstream must be a different IPv4 host on the LAN")
	}
	if len(c.Clients) == 0 || len(c.Clients) > 256 {
		return errors.New("select between 1 and 256 individual IPv4 clients")
	}
	seen := map[netip.Addr]bool{subnet.Addr(): true, upstream: true}
	for i, raw := range c.Clients {
		client, err := netip.ParseAddr(raw)
		if err != nil || !usable(client, subnet) || seen[client] {
			return fmt.Errorf("client %d must be a unique IPv4 LAN host other than the gateway or upstream", i+1)
		}
		seen[client] = true
	}
	return nil
}

func Script(c Config) (string, error) {
	if err := Validate(c); err != nil {
		return "", err
	}
	subnet := netip.MustParsePrefix(c.Address)
	rendered := strings.NewReplacer(
		"@IFACE@", c.Interface,
		"@CIDR@", c.Address,
		"@LAN@", subnet.Masked().String(),
		"@ADDRESS@", subnet.Addr().String(),
		"@UPSTREAM@", c.Upstream,
		"@CLIENTS@", strings.Join(c.Clients, ", "),
	).Replace(script)
	tag := fmt.Sprintf("%x", sha256.Sum256([]byte(rendered)))[:16]
	return strings.ReplaceAll(rendered, "@TAG@", tag), nil
}
