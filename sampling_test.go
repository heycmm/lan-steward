package main

import (
	"net/netip"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/meter"
	"lansteward/internal/quota"
)

func TestDelayedAndDuplicateSamplesDoNotDropTime(t *testing.T) {
	t.Chdir(t.TempDir())
	const client, host, app, mac, ip = "192.0.2.20", "video.example.org", "腾讯视频", "02:00:00:00:00:20", "198.51.100.7"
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
	p := quota.Policy{Clients: []string{client}, Apps: []string{app}, DailySeconds: 300,
		Clock: quota.ClockTraffic, ThresholdBPS: 10, Enabled: true}
	if err := s.commitEdit(quotaChange{action: "save", policy: p, until: 0}); err != nil {
		t.Fatal(err)
	}
	s.observe(client, host, netip.MustParseAddr(ip), 300)
	row := meter.Row{Pair: meter.Pair{Client: client, Remote: ip}, MAC: mac, Bytes: 2000}
	t0 := time.Now().Unix()
	if err := s.advance(&meter.Sample{At: t0, OK: true}, t0); err != nil {
		t.Fatal(err)
	}
	// A valid interval delivered after a 4s internal stall must still count.
	if err := s.advance(&meter.Sample{At: t0 + 1, OK: true, Rows: []meter.Row{row}}, t0+5); err != nil {
		t.Fatal(err)
	}
	if got := q.items[0].State; got.Used != 1 || got.Gaps != 0 {
		t.Fatalf("delayed valid sample was dropped: %+v", got)
	}
	// Duplicate valid and invalid receipts for the same second are no-ops.
	if err := s.advance(&meter.Sample{At: t0 + 1, OK: true, Rows: []meter.Row{row}}, t0+5); err != nil {
		t.Fatal(err)
	}
	if err := s.advance(&meter.Sample{At: t0 + 1, OK: false}, t0+5); err != nil {
		t.Fatal(err)
	}
	if got := q.items[0].State; got.Used != 1 || got.Gaps != 0 || got.Gap {
		t.Fatalf("duplicate sample changed accounting: %+v", got)
	}
	if err := s.advance(&meter.Sample{At: t0 + 2, OK: true, Rows: []meter.Row{row}}, t0+6); err != nil {
		t.Fatal(err)
	}
	if got := q.items[0].State; got.Used != 2 || got.Gaps != 0 {
		t.Fatalf("next second after duplicates was lost: %+v", got)
	}
	// An out-of-order old batch is ignored rather than counted or flagged.
	if err := s.advance(&meter.Sample{At: t0 + 1, OK: true, Rows: []meter.Row{row}}, t0+6); err != nil {
		t.Fatal(err)
	}
	if got := q.items[0].State; got.Used != 2 || got.Gaps != 0 {
		t.Fatalf("out-of-order sample changed accounting: %+v", got)
	}
}
