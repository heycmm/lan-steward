package main

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/meter"
)

func TestManualBlocksAndPausesReachIPScope(t *testing.T) {
	t.Chdir(t.TempDir())
	const client, host, app = "192.0.2.20", "video.example.org", "腾讯视频"
	idx, err := compile(seed(), map[string]string{host: app})
	if err != nil {
		t.Fatal(err)
	}
	s := &service{preview: true, paused: make(map[scope]time.Time),
		cfg: settings{Config: gateway.Config{Clients: []string{client}}}, index: idx}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	q := s.usage
	q.mode, q.lan = "packet", netip.MustParsePrefix("192.0.2.9/24")
	ip := netip.MustParseAddr("198.51.100.7")
	s.observe(client, host, ip, 300)
	pair := meter.Pair{Client: client, Remote: ip.String()}
	hasPair := func(pairs []meter.Pair) bool { return slices.Contains(pairs, pair) }

	if pairs, _, _ := s.destinations(q.items, time.Now().Unix()); hasPair(pairs) {
		t.Fatal("unblocked application produced a deny pair")
	}
	if _, err := s.editBlocks(blockChange{Client: client, Version: idx.version, Block: []string{app}}); err != nil {
		t.Fatal(err)
	}
	if pairs, _, _ := s.destinations(q.items, time.Now().Unix()); !hasPair(pairs) {
		t.Fatal("manual block did not reach DNS-derived IP scope")
	}
	if _, err := s.editBlocks(blockChange{Client: client, Version: idx.version, Unblock: []string{app}}); err != nil {
		t.Fatal(err)
	}
	if pairs, _, _ := s.destinations(q.items, time.Now().Unix()); hasPair(pairs) {
		t.Fatal("manual unblock left the IP pair enforced")
	}
	category := idx.names[app].Category
	if err := s.change(scope{client, category}, "pause", idx.version, time.Now()); err != nil {
		t.Fatal(err)
	}
	if pairs, _, _ := s.destinations(q.items, time.Now().Unix()); !hasPair(pairs) {
		t.Fatal("category pause did not reach DNS-derived IP scope")
	}
	if err := s.change(scope{client, category}, "resume", idx.version, time.Now()); err != nil {
		t.Fatal(err)
	}
	if pairs, _, _ := s.destinations(q.items, time.Now().Unix()); hasPair(pairs) {
		t.Fatal("category resume left the IP pair enforced")
	}
}

func TestUnknownDNSDoesNotPoisonKnownLease(t *testing.T) {
	t.Chdir(t.TempDir())
	const client, host, app = "192.0.2.20", "video.example.org", "腾讯视频"
	idx, err := compile(seed(), map[string]string{host: app})
	if err != nil {
		t.Fatal(err)
	}
	s := &service{preview: true, cfg: settings{Config: gateway.Config{Clients: []string{client}}}, index: idx}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	q := s.usage
	q.mode, q.lan = "packet", netip.MustParsePrefix("192.0.2.9/24")
	ip := netip.MustParseAddr("198.51.100.8")
	now := time.Now().Unix()
	s.observe(client, host, ip, 300)
	pair := meter.Pair{Client: client, Remote: ip.String()}
	s.mu.Lock()
	held := q.flows[pair]
	held.Hold = now + 120
	q.flows[pair] = held
	s.mu.Unlock()
	s.observe(client, "unmapped.example.net", ip, 300)
	s.mu.Lock()
	got := q.flows[pair]
	s.mu.Unlock()
	if got.App != app || got.Hold != now+120 {
		t.Fatalf("unmapped hostname cleared known attribution or active hold: %+v", got)
	}
	s.observe(client, "www.bilibili.com", ip, 300)
	s.mu.Lock()
	got = q.flows[pair]
	s.mu.Unlock()
	if got.App != "" {
		t.Fatalf("two mapped applications on one IP were not marked ambiguous: %+v", got)
	}
}

func TestDeniedConnectionSurvivesClassifierExpiry(t *testing.T) {
	t.Chdir(t.TempDir())
	const client, app, mac = "192.0.2.20", "腾讯视频", "02:00:00:00:00:20"
	idx, err := compile(seed(), map[string]string{"video.example.org": app})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	expired := meter.Flow{Pair: meter.Pair{Client: client, Remote: "198.51.100.9"}, Proto: 6, ClientPort: 41000, RemotePort: 443}
	other := meter.Flow{Pair: meter.Pair{Client: client, Remote: "198.51.100.10"}, Proto: 6, ClientPort: 41001, RemotePort: 443}
	d := newInspection()
	d.tracked[expired] = connection{app: app, mac: mac, until: now - 10}
	d.tracked[other] = connection{app: "知乎", mac: mac, until: now - 10}
	s := &service{preview: true, index: idx, paused: make(map[scope]time.Time),
		cfg:   settings{Config: gateway.Config{Clients: []string{client}}},
		usage: &usageState{inspect: d, local: localPlan{connectionOnly: true}, flows: map[meter.Pair]lease{}}}
	if _, err := s.editBlocks(blockChange{Client: client, Version: idx.version, Block: []string{app}}); err != nil {
		t.Fatal(err)
	}
	limits := s.connectionLimits(now)
	if !slices.Equal(limits, []meter.Flow{expired}) {
		t.Fatalf("expired denied tuple was not retained: %+v", limits)
	}
	if _, ok := d.tracked[other]; ok {
		t.Fatal("expired non-denied tuple was not cleared")
	}
	// A resumed flow revives the classifier baseline and is still attributed.
	row := meter.Row{Pair: expired.Pair, Proto: 6, ClientPort: 41000, RemotePort: 443, MAC: mac, Bytes: 4096}
	if _, err := s.editBlocks(blockChange{Client: client, Version: idx.version, Unblock: []string{app}}); err != nil {
		t.Fatal(err)
	}
	observed := s.attribute(meter.Sample{At: now, OK: true, Rows: []meter.Row{row}}, now)
	if got := d.tracked[expired]; got.until <= now || got.app != app {
		t.Fatalf("expired tuple was not revived on traffic: %+v", got)
	}
	if observed.payload[appKey{client, app}].connection != 4096 {
		t.Fatalf("revived tuple bytes were not attributed: %+v", observed.payload)
	}
}
