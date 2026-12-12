package resolver

import (
	"net/netip"

	"github.com/miekg/dns"
)

// Follow only the question's alias chain. Never associate glue, unrelated
// answers, ambiguous aliases, partial responses, or non-cacheable addresses.
func observeAnswers(msg *dns.Msg, client, domain string, observe func(string, string, netip.Addr, uint32)) {
	if !msg.Response || msg.Zero || msg.Truncated || msg.Opcode != dns.OpcodeQuery || msg.Rcode != dns.RcodeSuccess || len(msg.Question) != 1 {
		return
	}
	q := msg.Question[0]
	name := dns.CanonicalName(q.Name)
	if q.Qtype != dns.TypeA || q.Qclass != dns.ClassINET || domain == "" || name != domain+"." {
		return
	}
	answers := make(map[string][]dns.RR)
	for _, rr := range msg.Answer {
		if rr.Header().Class == dns.ClassINET {
			owner := dns.CanonicalName(rr.Header().Name)
			answers[owner] = append(answers[owner], rr)
		}
	}
	ttl := ^uint32(0)
	for len(answers[name]) != 0 {
		records := answers[name]
		delete(answers, name) // A cycle cannot revisit a deleted owner.
		target := ""
		var addresses []*dns.A
		for _, rr := range records {
			switch r := rr.(type) {
			case *dns.CNAME:
				next := dns.CanonicalName(r.Target)
				if _, ok := dns.IsDomainName(next); !ok || next == "." || (target != "" && target != next) || !cacheable(r.Hdr.Ttl) {
					return
				}
				target = next
				ttl = min(ttl, r.Hdr.Ttl)
			case *dns.A:
				addresses = append(addresses, r)
			}
		}
		if target != "" {
			if len(addresses) != 0 {
				return
			}
			name = target
			continue
		}
		for _, a := range addresses {
			ip, ok := netip.AddrFromSlice(a.A)
			ip = ip.Unmap()
			if ok && ip.Is4() && ip.IsGlobalUnicast() && cacheable(a.Hdr.Ttl) {
				observe(client, domain, ip, min(ttl, a.Hdr.Ttl))
			}
		}
		return
	}
}

// A TTL with the high bit set is treated as zero (RFC 2181, section 8).
func cacheable(ttl uint32) bool {
	return ttl > 0 && ttl < 1<<31
}
