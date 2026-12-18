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
	LANAccess bool   `json:"lan_access,omitempty"`
	Router    string `json:"router,omitempty"`
	// RoutedClient names one managed host behind Router, never an entire VPN subnet.
	RoutedClient string `json:"routed_client,omitempty"`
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
	if len(c.Clients) > 256 {
		return errors.New("select at most 256 individual IPv4 clients")
	}
	seen := map[netip.Addr]bool{subnet.Addr(): true, upstream: true}
	if c.LANAccess {
		if subnet.Bits() < 8 || !subnet.Masked().Addr().IsGlobalUnicast() || subnet.Masked().Addr().As4()[0] >= 224 {
			return errors.New("LAN forwarding requires a unicast LAN prefix")
		}
	}
	if (c.LANAccess && c.Router != "") || c.RoutedClient != "" {
		router, err := netip.ParseAddr(c.Router)
		if err != nil || !usable(router, subnet) || router == subnet.Addr() {
			return errors.New("invalid LAN router address")
		}
		seen[router] = true
	}
	var routed netip.Addr
	if c.RoutedClient != "" {
		routed, err = netip.ParseAddr(c.RoutedClient)
		if err != nil || !routed.Is4() || !routed.IsPrivate() || subnet.Contains(routed) || c.Router == c.Upstream {
			return errors.New("routed_client requires one private IPv4 host outside the LAN and a LAN router distinct from upstream")
		}
	}
	if len(c.Clients) == 0 && (c.Clients == nil || c.Router == "" || c.Peers().Empty()) {
		return errors.New("an empty client list requires explicit LAN forwarding, router and usable peers")
	}
	for i, raw := range c.Clients {
		client, err := netip.ParseAddr(raw)
		if err != nil || (client != routed && !usable(client, subnet)) || seen[client] {
			return fmt.Errorf("client %d must be a unique IPv4 LAN host other than the gateway or upstream", i+1)
		}
		seen[client] = true
	}
	if routed.IsValid() && !seen[routed] {
		return errors.New("routed_client must also be listed in clients")
	}
	return nil
}

func Script(c Config) (string, error) {
	if err := Validate(c); err != nil {
		return "", err
	}
	subnet := netip.MustParsePrefix(c.Address)
	clients := strings.Join(c.Clients, ", ")
	elements := ""
	if clients != "" {
		elements = " elements = { " + clients + " };"
	}
	forwardSet := "@clients"
	peers := ""
	dns := ""
	router := ""
	if c.RoutedClient != "" {
		router = c.Router
	}
	if c.LANAccess {
		forwardSet = "@lan_peers"
		ranges := c.Peers().ranges()
		if c.RoutedClient != "" {
			if ranges != "" {
				ranges += ", "
			}
			ranges += c.RoutedClient
		}
		peers = "add set ip lan_steward lan_peers { type ipv4_addr; flags interval; elements = { " + ranges + " }; }"
		dns = `add rule ip lan_steward dns iifname "$iface" ip saddr @lan_peers ip daddr $addr meta l4proto { tcp, udp } th dport 53 counter dnat to $addr:1053`
	}
	rendered := strings.NewReplacer(
		"@FORWARD_SET@", forwardSet,
		"@PEER_TABLE@", peers,
		"@LAN_DNS@", dns,
		"@LAN_ACCESS@", fmt.Sprint(c.LANAccess),
		"@IFACE@", c.Interface,
		"@CIDR@", c.Address,
		"@LAN@", subnet.Masked().String(),
		"@ADDRESS@", subnet.Addr().String(),
		"@UPSTREAM@", c.Upstream,
		"@ROUTER@", router,
		"@ROUTED@", c.RoutedClient,
		"@CLIENTS@", clients,
		"@CLIENT_ELEMENTS@", elements,
	).Replace(script)
	tag := fmt.Sprintf("%x", sha256.Sum256([]byte(rendered)))[:16]
	return strings.ReplaceAll(rendered, "@TAG@", tag), nil
}
