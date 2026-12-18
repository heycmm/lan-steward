package meter

import (
	"encoding/json"
	"errors"
	"net/netip"
	"slices"

	"lansteward/internal/gateway"
)

const MaxFlows = 8192

// Flow is always oriented from the managed client to the remote endpoint,
// including when the packet was sampled after reverse NAT on the reply path.
type Flow struct {
	Pair
	Proto      uint8  `json:"proto"`
	ClientPort uint16 `json:"client_port"`
	RemotePort uint16 `json:"remote_port"`
}

func (r Row) Flow() Flow {
	return Flow{Pair: r.Pair, Proto: r.Proto, ClientPort: r.ClientPort, RemotePort: r.RemotePort}
}

// Both lists are replaced in a single nftables transaction. No hostname,
// arbitrary rule text or packet data crosses this control channel.
type restrictions struct {
	Pairs []Pair `json:"pairs"`
	Flows []Flow `json:"flows"`
}

func validPair(c gateway.Config, p Pair) bool {
	lan, err := netip.ParsePrefix(c.Address)
	if err != nil || !lan.Addr().Is4() || !slices.Contains(c.Clients, p.Client) {
		return false
	}
	client, err := netip.ParseAddr(p.Client)
	if err != nil || !client.Is4() || client == lan.Addr() || p.Client == c.Upstream {
		return false
	}
	if !lan.Contains(client) && (p.Client != c.RoutedClient || !client.IsPrivate()) {
		return false
	}
	remote, err := netip.ParseAddr(p.Remote)
	return err == nil && ValidRemote(remote, lan)
}

func dataPort(port uint16) bool {
	return port != 0 && port != 53 && port != 853
}

// IsValid enforces the same limits for the classifier and privileged writer.
func IsValid(c gateway.Config, f Flow) bool {
	return (f.Proto == 6 || f.Proto == 17) && dataPort(f.ClientPort) && dataPort(f.RemotePort) && validPair(c, f.Pair)
}

type nftSet struct {
	Name     string          `json:"name"`
	Elements json.RawMessage `json:"elem"`
}

// Use numeric nft output for protocol and service fields, keeping the
// readback independent of host protocol and service name databases.
func readElements(set nftSet, width int) ([]Flow, error) {
	var elements []struct {
		Fields []json.RawMessage `json:"concat"`
	}
	if len(set.Elements) > 0 {
		if err := json.Unmarshal(set.Elements, &elements); err != nil {
			return nil, errors.New("unexpected nft element format")
		}
	}
	result := make([]Flow, 0, len(elements))
	for _, element := range elements {
		fields := element.Fields
		var f Flow
		if len(fields) != width || json.Unmarshal(fields[0], &f.Client) != nil || json.Unmarshal(fields[1], &f.Remote) != nil {
			return nil, errors.New("unexpected nft address tuple")
		}
		if width == 5 && (json.Unmarshal(fields[2], &f.Proto) != nil || json.Unmarshal(fields[3], &f.ClientPort) != nil || json.Unmarshal(fields[4], &f.RemotePort) != nil) {
			return nil, errors.New("unexpected nft connection tuple")
		}
		result = append(result, f)
	}
	return result, nil
}

func verifyRestrictions(output []byte, limits restrictions) error {
	var listing struct {
		Items []struct {
			Set *nftSet `json:"set"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(output, &listing); err != nil {
		return errors.New("could not decode nft set readback")
	}
	want := make(map[Flow]bool, len(limits.Pairs)+len(limits.Flows))
	for _, p := range limits.Pairs {
		want[Flow{Pair: p}] = true
	}
	for _, f := range limits.Flows {
		want[f] = true
	}
	widths := map[string]int{"denied_flows": 2, "denied_connections": 5}
	for _, item := range listing.Items {
		if item.Set == nil {
			continue
		}
		set := item.Set
		width, ok := widths[set.Name]
		if !ok {
			continue
		}
		delete(widths, set.Name)
		flows, err := readElements(*set, width)
		if err != nil {
			return err
		}
		for _, f := range flows {
			if !want[f] {
				return errors.New("unexpected nft element")
			}
			delete(want, f)
		}
	}
	if len(widths) != 0 {
		return errors.New("missing nft set")
	}
	if len(want) != 0 {
		return errors.New("missing nft element")
	}
	return nil
}
