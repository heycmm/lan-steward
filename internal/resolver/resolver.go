// Package resolver forwards authorized IPv4 clients' DNS queries to one fixed upstream.
package resolver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"time"

	"lansteward/internal/gateway"

	"github.com/miekg/dns"
	"golang.org/x/sync/errgroup"
)

func unicast(ip netip.Addr) bool {
	return ip.Is4() && (ip.IsGlobalUnicast() || ip.IsLoopback())
}

// Serve listens on both transports until cancellation or a server error.
// decide and observe may run concurrently. An optional observer receives only
// IPv4 addresses from successful replies, associated with the original question.
func Serve(ctx context.Context, address, upstream string, clients []string, peers gateway.PeerSet, decide func(client, domain string) bool, observe func(client, domain string, ip netip.Addr, ttl uint32)) error {
	local, err := netip.ParseAddrPort(address)
	if err != nil || !unicast(local.Addr()) || local.Port() == 0 {
		return errors.New("DNS requires a specific IPv4 listen address and port")
	}
	remote, err := netip.ParseAddrPort(upstream)
	if err != nil || !unicast(remote.Addr()) || remote.Port() == 0 || remote == local {
		return errors.New("DNS requires a distinct IPv4 upstream address and port")
	}
	if decide == nil || len(clients) == 0 && peers.Empty() {
		return errors.New("DNS requires a policy and explicit clients or LAN peers")
	}
	allowed := make(map[string]bool, len(clients))
	for i, client := range clients {
		ip, err := netip.ParseAddr(client)
		if err != nil || !unicast(ip) {
			return fmt.Errorf("DNS client %d requires an IPv4 unicast address", i+1)
		}
		allowed[client] = true
	}

	group, lifetime := errgroup.WithContext(ctx)
	slots := make(chan struct{}, 256)
	handler := dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		host, _, err := net.SplitHostPort(w.RemoteAddr().String())
		managed := allowed[host]
		addr, parseErr := netip.ParseAddr(host)
		if err != nil || parseErr != nil || (!managed && !peers.Contains(addr)) || !ordinaryQuery(req) {
			write(w, new(dns.Msg).SetRcode(req, dns.RcodeRefused))
			return
		}
		domain := strings.TrimSuffix(dns.CanonicalName(req.Question[0].Name), ".")
		if managed && decide(host, domain) {
			write(w, new(dns.Msg).SetRcode(req, dns.RcodeRefused))
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			reply := forward(lifetime, w.RemoteAddr().Network(), upstream, req)
			if write(w, reply) && managed && observe != nil {
				observeAnswers(reply, host, domain, observe)
			}
		default:
			write(w, new(dns.Msg).SetRcode(req, dns.RcodeServerFailure))
		}
	})
	for _, network := range []string{"udp4", "tcp4"} {
		group.Go(func() error { return listen(lifetime, network, address, handler) })
	}
	return group.Wait()
}

func listen(ctx context.Context, network, address string, handler dns.Handler) error {
	ready := make(chan struct{})
	done := make(chan error, 1)
	server := &dns.Server{
		Net: network, Addr: address, Handler: handler, UDPSize: 4096,
		NotifyStartedFunc: func() { close(ready) },
	}
	go func() { done <- server.ListenAndServe() }()
	select {
	case <-ready:
	case err := <-done:
		return fmt.Errorf("start DNS %s, check bind address and port (%T)", network, err)
	}
	select {
	case <-ctx.Done():
		return errors.Join(server.Shutdown(), <-done)
	case err := <-done:
		return fmt.Errorf("DNS %s stopped unexpectedly (%T)", network, err)
	}
}

func ordinaryQuery(m *dns.Msg) bool {
	if m.Response || m.Opcode != dns.OpcodeQuery || m.Truncated || m.Zero || m.Rcode != dns.RcodeSuccess ||
		len(m.Question) != 1 || len(m.Answer)+len(m.Ns) > 0 || m.Question[0].Qclass != dns.ClassINET {
		return false
	}
	t := m.Question[0].Qtype
	if t == 0 || t == dns.TypeOPT || (dns.TypeTKEY <= t && t <= dns.TypeANY) {
		return false
	}
	opt := m.IsEdns0()
	return len(m.Extra) == 0 || len(m.Extra) == 1 && opt != nil && opt.Version() == 0 && opt.Hdr.Name == "."
}

func forward(ctx context.Context, network, upstream string, req *dns.Msg) *dns.Msg {
	q := req.Question[0]
	query := new(dns.Msg).SetQuestion(q.Name, q.Qtype)
	query.RecursionDesired = req.RecursionDesired
	query.CheckingDisabled = req.CheckingDisabled
	query.AuthenticatedData = req.AuthenticatedData
	// Rebuild EDNS with only size and DO. Never relay client subnets or cookies.
	size := uint16(dns.MinMsgSize)
	if opt := req.IsEdns0(); opt != nil {
		size = min(max(opt.UDPSize(), dns.MinMsgSize), 1232)
		query.SetEdns0(size, opt.Do())
	}
	client := dns.Client{Net: network, Timeout: 1500 * time.Millisecond}
	for attempt := 1; attempt <= 2 && ctx.Err() == nil; attempt++ {
		reply, _, err := client.ExchangeContext(ctx, query, upstream)
		if err == nil && reply.Response && reply.Id == query.Id && reply.Opcode == query.Opcode &&
			len(reply.Question) == 1 && reply.Question[0] == q && (reply.Rcode != dns.RcodeServerFailure || attempt == 2) {
			reply.Id = req.Id
			if network == "udp" {
				reply.Truncate(int(size))
			}
			return reply
		}
		if ctx.Err() == nil {
			slog.Warn("DNS exchange failed or invalid reply", "transport", network, "attempt", attempt, "error_type", fmt.Sprintf("%T", err))
		}
	}
	return new(dns.Msg).SetRcode(req, dns.RcodeServerFailure)
}

func write(w dns.ResponseWriter, msg *dns.Msg) bool {
	if err := w.WriteMsg(msg); err != nil {
		slog.Warn("DNS response write failed", "error_type", fmt.Sprintf("%T", err))
		return false
	}
	return true
}
