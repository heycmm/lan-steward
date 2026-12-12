package main

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"lansteward/internal/meter"
	"lansteward/internal/quota"
)

type appKey struct{ client, name string }
type lease struct {
	Hold int64 `json:"hold,omitempty"`
	meter.Pair
	App   string `json:"app"`
	Until int64  `json:"until"`
}

// DNS answers describe possible destinations. Only subsequent payload samples
// count as activity. An ambiguous address is not charged or blocked by IP.
func (s *service) observe(client, domain string, ip netip.Addr, ttl uint32) {
	q := s.usage
	if q == nil || q.mode == "off" || ttl == 0 || !meter.ValidRemote(ip, q.lan) {
		return
	}
	pair := meter.Pair{Client: client, Remote: ip.String()}
	now := time.Now().Unix()
	s.mu.Lock()
	defer s.mu.Unlock()
	app := s.index.match(domain).Name
	previous := q.flows[pair]
	expires := now + int64(min(ttl, 3600))
	if max(previous.Until, previous.Hold) > now && previous.App != app {
		app = ""
		expires = max(previous.Until, expires)
		previous.Hold = 0
	}
	if previous.Until == 0 && len(q.flows) >= meter.MaxPairs {
		q.overflow = true
		return
	}
	q.flows[pair] = lease{Pair: pair, App: app, Until: expires, Hold: previous.Hold}
}

type observed struct {
	payload map[appKey]int64
	macs    map[string]string
	valid   bool
}

// Caller holds s.mu. The C sampler already groups one client's MAC and IP pair.
func (s *service) attribute(batch meter.Sample, now int64) observed {
	q := s.usage
	o := observed{payload: map[appKey]int64{}, macs: map[string]string{}, valid: batch.OK && !q.overflow}
	q.overflow = false
	if !o.valid || len(batch.Rows) > meter.MaxPairs {
		o.valid = false
		return o
	}
	for _, row := range batch.Rows {
		if !slices.Contains(s.cfg.Clients, row.Client) || row.Bytes <= 0 || row.Bytes > 1<<50 {
			o.valid = false
			break
		}
		mac, err := net.ParseMAC(row.MAC)
		if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
			o.valid = false
			break
		}
		value := mac.String()
		if prior := o.macs[row.Client]; prior != "" && prior != value {
			value = "conflict"
		}
		o.macs[row.Client] = value
		dest := q.flows[row.Pair]
		if dest.App == "" || dest.Until <= now {
			continue
		}
		k := appKey{row.Client, dest.App}
		if !s.quotaDeny[k] {
			o.payload[k] += row.Bytes
			// Keep a live, uniquely identified stream across short DNS TTLs.
			dest.Until = max(dest.Until, now+30)
			q.flows[row.Pair] = dest
		}
	}
	return o
}

func samplePolicy(item allowance, o observed, now int64) allowance {
	p := item.Policy
	if !p.Enabled {
		return item
	}
	var bytes int64
	owner := item.MAC
	valid := o.valid
	conflict, identified := false, false
	for _, client := range p.Clients {
		mac := o.macs[client]
		if mac != "" {
			identified = true
			if mac == "conflict" || owner != "" && owner != mac {
				conflict = true
			}
			owner = mac
		}
		for _, app := range p.Apps {
			bytes += o.payload[appKey{client, app}]
		}
	}
	if identified && valid {
		item.Conflict = conflict
	}
	valid = valid && !item.Conflict
	if valid && bytes > 0 {
		item.MAC = owner
	}
	item.State = quota.Sample(p, item.State, now, bytes, valid)
	return item
}

func scopeOf(items []allowance, now int64) (map[appKey]bool, map[appKey]bool) {
	watched := map[appKey]bool{}
	denied := map[appKey]bool{}
	for _, item := range items {
		p := item.Policy
		if !p.Enabled || item.Conflict {
			continue
		}
		blocked := quota.Reason(p, item.State, now) != ""
		for _, client := range p.Clients {
			for _, name := range p.Apps {
				key := appKey{client, name}
				watched[key] = true
				if blocked {
					denied[key] = true
				}
			}
		}
	}
	return watched, denied
}

func (s *service) destinations(items []allowance, now int64) ([]meter.Pair, []lease, map[appKey]bool) {
	watched, denied := scopeOf(items, now)
	pairs := []meter.Pair{}
	var hints []lease
	// Preserve the last unambiguous targets for enforcement only. A retained
	// expired DNS answer is never used to bill fresh traffic.
	holds := map[appKey]int64{}
	for _, a := range items {
		if !a.Policy.Enabled || a.Conflict {
			continue
		}
		until := max(a.State.RestUntil, a.State.Deadline)
		if a.State.Deadline > 0 {
			until += a.Policy.RestSeconds
		}
		if a.State.Pending {
			until = max(until, now+a.Policy.RestSeconds+5)
		}
		if a.Policy.DailySeconds > 0 && a.State.Used >= a.Policy.DailySeconds {
			until = max(until, ((now+28800)/86400+1)*86400-28800)
		}
		if until > now {
			for _, client := range a.Policy.Clients {
				for _, name := range a.Policy.Apps {
					holds[appKey{client, name}] = until
				}
			}
		}
	}
	s.mu.Lock()
	for k, v := range s.usage.flows {
		key := appKey{k.Client, v.App}
		if until := holds[key]; until > now && max(v.Until, v.Hold) >= now {
			v.Hold = until
		} else {
			v.Hold = 0
		}
		s.usage.flows[k] = v
		if max(v.Until, v.Hold) <= now {
			delete(s.usage.flows, k)
			continue
		}
		if watched[key] {
			hints = append(hints, v)
		}
		if denied[key] {
			pairs = append(pairs, k)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(pairs, func(a, b meter.Pair) int {
		if a.Client == b.Client {
			return strings.Compare(a.Remote, b.Remote)
		}
		return strings.Compare(a.Client, b.Client)
	})
	return pairs, hints, denied
}
