package gateway

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"strings"
)

// PeerSet is the directly connected unicast range minus addresses that can
// route a packet back to this gateway. Managed clients remain a separate set.
type PeerSet struct {
	subnet   netip.Prefix
	reserved []netip.Addr
}

func (c Config) Peers() PeerSet {
	if !c.LANAccess {
		return PeerSet{}
	}
	local := netip.MustParsePrefix(c.Address)
	lan := local.Masked()
	last := lan.Addr().As4()
	binary.BigEndian.PutUint32(last[:], binary.BigEndian.Uint32(last[:])|(^uint32(0)>>lan.Bits()))
	exclude := []netip.Addr{lan.Addr(), local.Addr(), netip.MustParseAddr(c.Upstream), netip.AddrFrom4(last)}
	if c.Router != "" {
		exclude = append(exclude, netip.MustParseAddr(c.Router))
	}
	slices.SortFunc(exclude, netip.Addr.Compare)
	return PeerSet{subnet: lan, reserved: slices.Compact(exclude)}
}

func (peers PeerSet) Contains(addr netip.Addr) bool {
	return peers.subnet.Contains(addr) && !slices.Contains(peers.reserved, addr)
}

func (peers PeerSet) Empty() bool {
	return peers.ranges() == ""
}

func (peers PeerSet) ranges() string {
	var spans []string
	for i := 1; i < len(peers.reserved); i++ {
		start, end := peers.reserved[i-1].Next(), peers.reserved[i].Prev()
		switch start.Compare(end) {
		case -1:
			spans = append(spans, start.String()+"-"+end.String())
		case 0:
			spans = append(spans, start.String())
		}
	}
	return strings.Join(spans, ", ")
}
