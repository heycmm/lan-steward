package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"slices"
	"time"

	"lansteward/internal/meter"
)

// Classifier state outlives short idle periods. A connection that resumes after
// a pause is revived by its next meter row; denied tuples are retained even
// longer while the restriction is active.
const connectionTTL int64 = 30 * 60

// The in-memory key uses the original client side of NAT in both directions.
// Never retain a hostname, URL or packet body in the connection table.
type connection struct {
	app   string
	mac   string
	until int64
}

type inspectionStatus struct {
	Enabled    bool   `json:"enabled"`
	Ready      bool   `json:"ready"`
	Identified uint64 `json:"identified"`
	Tracked    int    `json:"tracked"`
	Denied     int    `json:"denied"`
}

type inspection struct {
	ready      bool
	identified uint64
	tracked    map[meter.Flow]connection
	applied    []meter.Flow
	nextSweep  int64
}

type classification struct {
	meter.Flow
	MAC   string `json:"mac"`
	Host  string `json:"host"`
	Ready *bool  `json:"ready"`
}

func newInspection() *inspection {
	return &inspection{tracked: make(map[meter.Flow]connection)}
}

// State changes and accounting are serialized by usage.mu. Only the
// classifier output pipe contains transient domain names.
func (s *service) classify(ev classification, now int64) bool {
	q := s.usage
	d := q.inspect
	if ev.Ready != nil {
		d.ready = *ev.Ready
		return false
	}
	if !d.ready || !meter.IsValid(s.cfg.Config, ev.Flow) {
		return false
	}
	addr, err := net.ParseMAC(ev.MAC)
	if err != nil || len(addr) != 6 || addr[0]&1 != 0 || addr.String() == "00:00:00:00:00:00" {
		return false
	}
	old := d.tracked[ev.Flow]
	// A fresh SYN or UDP session invalidates a previous port assignment.
	if ev.Host == "" {
		if ev.Proto == 17 && old.app != "" {
			// A UDP idle reset may be followed by short-header QUIC packets
			// that cannot be reclassified. Keep an active denied attribution
			// until a new hostname arrives instead of releasing the tuple.
			s.mu.Lock()
			app, found := s.index.names[old.app]
			denied := found && s.deniedLocked(ev.Client, app, time.Unix(now, 0))
			s.mu.Unlock()
			if denied {
				old.until = now + connectionTTL
				d.tracked[ev.Flow] = old
				return false
			}
		}
		delete(d.tracked, ev.Flow)
		return old.app != ""
	}
	if !validHost(ev.Host) {
		return false
	}
	s.mu.Lock()
	app := s.index.match(ev.Host)
	limited := app.Name != "" && s.deniedLocked(ev.Client, app, time.Unix(now, 0))
	hint := q.flows[ev.Pair]
	conflict := hint.App != "" && hint.App != app.Name && max(hint.Hold, hint.Until) > now
	if conflict {
		// Different names on the same CDN address must never be billed or
		// blocked as one app. Keep the precise, per-connection evidence.
		hint.App = ""
		hint.Until = max(hint.Until, now+120)
		hint.Hold = 0
		q.flows[ev.Pair] = hint
	}
	s.mu.Unlock()
	if old.until == 0 && len(d.tracked) >= meter.MaxFlows {
		d.sweep(now)
		if len(d.tracked) >= meter.MaxFlows {
			return conflict
		}
	}
	if app.Name != "" && (old.app != app.Name || old.until <= now || old.mac != addr.String()) {
		d.identified++
	}
	d.tracked[ev.Flow] = connection{app: app.Name, mac: addr.String(), until: now + connectionTTL}
	return conflict || limited || old.app != "" && app.Name != old.app
}

func (d *inspection) sweep(now int64) {
	if now < d.nextSweep {
		return
	}
	d.nextSweep = now + 1
	for flow, v := range d.tracked {
		if v.until <= now {
			delete(d.tracked, flow)
		}
	}
}

func (s *service) connectionLimits(now int64) []meter.Flow {
	d := s.usage.inspect
	if d == nil {
		return nil
	}
	var denied []meter.Flow
	s.mu.Lock()
	at := time.Unix(now, 0)
	for f, conn := range d.tracked {
		if conn.app == "" {
			if conn.until <= now {
				delete(d.tracked, f)
			}
			continue
		}
		app, found := s.index.names[conn.app]
		if !found {
			if conn.until <= now {
				delete(d.tracked, f)
			}
			continue
		}
		if !s.deniedLocked(f.Client, app, at) {
			if conn.until <= now {
				delete(d.tracked, f)
			}
			continue
		}
		// A denied tuple stays enforced while its restriction lasts, even if
		// the classifier has not seen traffic for its idle deadline. Only
		// quota-derived denials are suppressed by a quota MAC conflict;
		// manual blocks and category pauses remain independent.
		if !s.manualDeniedLocked(f.Client, app, at) {
			allowed := true
			for _, a := range s.usage.items {
				if a.Policy.Enabled && slices.Contains(a.Policy.Clients, f.Client) && (a.Conflict || a.MAC != "" && a.MAC != conn.mac) {
					allowed = false
					break
				}
			}
			if !allowed {
				if conn.until <= now {
					delete(d.tracked, f)
				}
				continue
			}
		}
		if conn.until <= now {
			// Keep the mapping long enough for a resumed connection to be
			// metered again after the restriction ends, without re-blocking it.
			conn.until = now + connectionTTL
			d.tracked[f] = conn
		}
		denied = append(denied, f)
	}
	s.mu.Unlock()
	slices.SortFunc(denied, func(a, b meter.Flow) int {
		return cmp.Or(cmp.Compare(a.Client, b.Client), cmp.Compare(a.Remote, b.Remote), cmp.Compare(a.Proto, b.Proto), cmp.Compare(a.ClientPort, b.ClientPort), cmp.Compare(a.RemotePort, b.RemotePort))
	})
	return denied
}

// Read a bounded event stream. A malformed line after a helper restart does
// not stop IPv4 forwarding. The next readiness event re-enables classification.
func (s *service) runInspector(ctx context.Context) error {
	in := os.NewFile(4, "classifier")
	if in == nil {
		return errors.New("missing classifier pipe")
	}
	defer in.Close()
	stop := context.AfterFunc(ctx, func() { _ = in.Close() })
	defer stop()
	q := s.usage
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 2048), 4096)
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var ev classification
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			slog.Warn("invalid connection metadata ignored")
			continue
		}
		q.mu.Lock()
		urgent := s.classify(ev, time.Now().Unix())
		q.mu.Unlock()
		if urgent {
			select {
			case q.refresh <- struct{}{}:
			default:
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	q.mu.Lock()
	q.inspect.ready = false
	q.mu.Unlock()
	slog.Error("connection metadata stream unavailable")
	return nil
}
