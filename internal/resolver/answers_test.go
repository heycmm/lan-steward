package resolver

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"lansteward/internal/gateway"

	"github.com/miekg/dns"
	"golang.org/x/sync/errgroup"
)

func TestObserveForwardedAnswers(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	group, ctx := errgroup.WithContext(ctx)
	type observation struct {
		client, domain string
		ip             netip.Addr
		ttl            uint32
	}
	got := make(chan observation, 32)
	observe := func(client, domain string, ip netip.Addr, ttl uint32) {
		got <- observation{client, domain, ip, ttl}
	}
	t.Cleanup(func() {
		cancel()
		if err := group.Wait(); err != nil {
			t.Error(err)
		}
		close(got)
		var events []observation
		for item := range got {
			events = append(events, item)
		}
		want := []observation{
			{"127.0.0.1", "plain.test", netip.MustParseAddr("192.0.2.1"), 60},
			{"127.0.0.1", "alias.test", netip.MustParseAddr("192.0.2.2"), 30},
			{"127.0.0.1", "alias.test", netip.MustParseAddr("192.0.2.3"), 10},
		}
		slices.SortFunc(events, func(a, b observation) int { return a.ip.Compare(b.ip) })
		if !slices.Equal(events, want) {
			t.Errorf("unexpected observations: %+v", events)
		}
	})
	address := func(name string, last byte, ttl uint32) dns.RR {
		return &dns.A{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl}, A: net.IPv4(192, 0, 2, last)}
	}
	alias := func(name, target string, ttl uint32) dns.RR {
		return &dns.CNAME{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: ttl}, Target: target}
	}
	handler := dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		reply := new(dns.Msg).SetReply(req)
		q := req.Question[0].Name
		reply.Extra = []dns.RR{address(q, 99, 999)}
		reply.Answer = []dns.RR{address(q, 1, 60)}
		switch q {
		case "ALIAS.test.":
			reply.Answer = []dns.RR{address("end.test.", 2, 80), alias("via.test.", "END.test.", 45),
				address("other.test.", 9, 10), alias(q, "via.test.", 30), address("end.test.", 3, 10), address("end.test.", 4, 0)}
		case "missing.test.":
			reply.Answer = []dns.RR{alias(q, "absent.test.", 20)}
		case "loop.test.":
			reply.Answer = []dns.RR{alias(q, "via.test.", 10), alias("via.test.", q, 20)}
		case "zero.test.":
			reply.Answer = []dns.RR{alias(q, "via.test.", 0), address("via.test.", 4, 30)}
		case "split.test.":
			reply.Answer = []dns.RR{alias(q, "one.test.", 10), alias(q, "two.test.", 10), address("one.test.", 4, 30)}
		case "negative.test.":
			reply.Rcode = dns.RcodeNameError
		case "partial.test.":
			reply.Truncated = true
		}
		write(w, reply)
	})
	upstream := port(t)
	group.Go(func() error { return listen(ctx, "tcp4", upstream, handler) })
	waitTCP(t, upstream)
	addr := port(t)
	group.Go(func() error {
		return Serve(ctx, addr, upstream, []string{"127.0.0.1"}, gateway.PeerSet{}, func(string, string) bool { return false }, observe)
	})
	waitTCP(t, addr)
	client := dns.Client{Net: "tcp", Timeout: time.Second}
	for _, name := range []string{"plain", "ALIAS", "missing", "loop", "zero", "split", "negative", "partial"} {
		req := new(dns.Msg).SetQuestion(name+".test.", dns.TypeA)
		if _, _, err := client.Exchange(req, addr); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
