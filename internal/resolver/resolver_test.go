package resolver

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"lansteward/internal/gateway"

	"github.com/miekg/dns"
	"golang.org/x/sync/errgroup"
)

func port(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return l.Addr().String()
}

func waitTCP(t *testing.T, address string) {
	t.Helper()
	until := time.Now().Add(time.Second)
	for {
		conn, err := net.DialTimeout("tcp4", address, time.Second)
		if err == nil {
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			return
		}
		if time.Now().After(until) {
			t.Fatal("test listener did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForwarding(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	group, ctx := errgroup.WithContext(ctx)
	t.Cleanup(func() {
		cancel()
		if err := group.Wait(); err != nil {
			t.Error(err)
		}
	})
	var forwarded atomic.Int32
	handler := dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		forwarded.Add(1)
		if opt := req.IsEdns0(); opt == nil || len(opt.Option) != 0 || !opt.Do() {
			t.Error("expected EDNS DO without client subnet")
		}
		reply := new(dns.Msg).SetReply(req)
		if req.Question[0].Name == "wrong.test." {
			reply.Question[0].Name = "invalid.test."
		}
		write(w, reply)
	})
	upstream := port(t)
	for _, transport := range []string{"tcp4", "udp4"} {
		group.Go(func() error { return listen(ctx, transport, upstream, handler) })
	}
	waitTCP(t, upstream)
	decide := func(client, domain string) bool {
		return client == "127.0.0.1" && domain == "block.test"
	}
	addr, denied, ordinary := port(t), port(t), port(t)
	lan := gateway.Config{Address: "127.0.0.9/24", Upstream: "127.0.0.3", Router: "127.0.0.2", LANAccess: true, Clients: []string{}}
	group.Go(func() error { return Serve(ctx, ordinary, upstream, lan.Clients, lan.Peers(), decide, nil) })
	group.Go(func() error { return Serve(ctx, addr, upstream, []string{"127.0.0.1"}, gateway.PeerSet{}, decide, nil) })
	group.Go(func() error {
		return Serve(ctx, denied, upstream, []string{"192.0.2.1"}, gateway.PeerSet{}, decide, nil)
	})
	waitTCP(t, addr)
	waitTCP(t, denied)
	waitTCP(t, ordinary)
	for _, transport := range []string{"tcp", "udp"} {
		client := dns.Client{Net: transport, Timeout: time.Second}
		for _, tc := range []struct {
			address, name string
			qtype         uint16
			code          int
		}{
			{addr, "allow.test.", dns.TypeA, dns.RcodeSuccess},
			{addr, "BlocK.teSt.", dns.TypeAAAA, dns.RcodeRefused},
			{ordinary, "BlocK.teSt.", dns.TypeAAAA, dns.RcodeSuccess},
			{denied, "allow.test.", dns.TypeA, dns.RcodeRefused},
			{addr, "allow.test.", dns.TypeAXFR, dns.RcodeRefused},
			{addr, "wrong.test.", dns.TypeA, dns.RcodeServerFailure},
		} {
			req := new(dns.Msg).SetQuestion(tc.name, tc.qtype).SetEdns0(1232, true)
			req.IsEdns0().Option = []dns.EDNS0{&dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 24, Address: net.IPv4(192, 0, 2, 0)}}
			reply, _, err := client.Exchange(req, tc.address)
			if err != nil || reply.Rcode != tc.code || reply.Id != req.Id {
				t.Fatalf("%s expected DNS code %d, got %v (%v)", transport, tc.code, reply, err)
			}
		}
	}
	if forwarded.Load() != 8 {
		t.Errorf("expected four valid exchanges and four mismatched answers, got %d", forwarded.Load())
	}
}

func TestPartialBindFailure(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	address := busy.Addr().String()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := Serve(ctx, address, port(t), []string{"127.0.0.1"}, gateway.PeerSet{}, func(string, string) bool { return false }, nil); err == nil || ctx.Err() != nil {
		t.Fatal("failed TCP bind must promptly stop both transports")
	}
	udp, err := net.ListenPacket("udp4", address)
	if err != nil {
		t.Fatal("UDP port not released")
	}
	if err := udp.Close(); err != nil {
		t.Fatal(err)
	}
}
