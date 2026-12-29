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

// manualHoldSeconds keeps a DNS-derived pair enforced while a manual block or
// paused category remains active. It is renewed on every reconcile and cleared
// as soon as the block or pause ends.
const manualHoldSeconds int64 = 3600

// flowRetention keeps a recently active DNS-derived lease attributable only as
// long as the configured estimators can use it (RouterWeave-style evidence
// lifetime). A short base covers TTL churn; video gaps and local session quiet
// windows extend it, with a hard upper bound for the flow table.
const (
	flowRetentionBase  int64 = 30
	flowRetentionSlack int64 = 60
	flowRetentionMax   int64 = 600
)

func (s *service) flowRetention() int64 {
	retention := flowRetentionBase
	for _, a := range s.usage.items {
		if !a.Policy.Enabled {
			continue
		}
		if a.Policy.VideoApp != "" {
			retention = max(retention, a.Policy.VideoGapSeconds+flowRetentionSlack)
		}
		if a.Policy.Clock == quota.ClockTraffic && s.usage.local.applies(a.Policy) {
			retention = max(retention, sessionMaxWindow+flowRetentionSlack)
		}
	}
	return min(retention, flowRetentionMax)
}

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
	if q == nil || q.local.connectionOnly || q.mode == "off" || ttl == 0 || !meter.ValidRemote(ip, q.lan) {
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
		// Only two distinct mapped applications make an address ambiguous.
		// An unmapped hostname sharing a CDN address must not erase a known
		// application's lease or an active restriction hold.
		if previous.App == "" || app == "" {
			return
		}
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
	payload map[appKey]counts
	macs    map[string]string
	valid   bool
}

// Caller holds s.mu. The C sampler groups each client-side transport tuple.
func (s *service) attribute(batch meter.Sample, now int64) observed {
	q := s.usage
	o := observed{payload: map[appKey]counts{}, macs: map[string]string{}, valid: batch.OK && !q.overflow}
	q.overflow = false
	retention := s.flowRetention()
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
		if d := q.inspect; d != nil {
			f := row.Flow()
			if conn, ok := d.tracked[f]; ok && conn.mac == value {
				conn.until = now + connectionTTL
				d.tracked[f] = conn
				k := appKey{row.Client, conn.app}
				if conn.app != "" && !s.deniedLocked(row.Client, s.index.names[conn.app], time.Unix(now, 0)) {
					c := o.payload[k]
					c.connection += row.Bytes
					o.payload[k] = c
				}
				continue
			}
		}
		if q.local.connectionOnly {
			continue
		}
		dest := q.flows[row.Pair]
		if dest.App == "" || dest.Until <= now {
			continue
		}
		k := appKey{row.Client, dest.App}
		if !s.deniedLocked(row.Client, s.index.names[dest.App], time.Unix(now, 0)) {
			c := o.payload[k]
			c.dns += row.Bytes
			o.payload[k] = c
			// Keep a live, uniquely identified stream attributable across
			// short DNS TTLs, cached-playback pauses and reconnects, bounded
			// by the configured estimator windows.
			dest.Until = max(dest.Until, now+retention)
			q.flows[row.Pair] = dest
		}
	}
	return o
}

func samplePolicy(item allowance, o observed, now int64, prev activity) (allowance, activity) {
	return samplePolicyWindow(item, o, now, 1, prev)
}

func samplePolicyWindow(item allowance, o observed, now, seconds int64, prev activity) (allowance, activity) {
	p := item.Policy
	if !p.Enabled {
		return item, activity{}
	}
	bytes, apps := summarize(p, o)
	return billActivityWindow(identifyOwner(item, o, bytes), o, now, seconds, prev, bytes, apps)
}

func identifyOwner(item allowance, o observed, bytes int64) allowance {
	p := item.Policy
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
	}
	if identified && valid {
		item.Conflict = conflict
	}
	valid = valid && !item.Conflict
	if valid && bytes > 0 {
		item.MAC = owner
	}
	return item
}

func billActivity(item allowance, o observed, now int64, prev activity, bytes int64, apps []contribution) (allowance, activity) {
	return billActivityWindow(item, o, now, 1, prev, bytes, apps)
}

func billActivityWindow(item allowance, o observed, now, seconds int64, prev activity, bytes int64, apps []contribution) (allowance, activity) {
	p, before := item.Policy, item.State
	valid := o.valid && !item.Conflict
	if seconds == quota.SampleSeconds {
		item.State = quota.Sample(p, item.State, now, bytes, valid)
	} else {
		item.State = quota.SampleInterval(p, item.State, now, seconds, bytes, valid)
	}
	live := recordActivity(prev, before, item, now, bytes, apps)
	if p.VideoApp != "" {
		item, live = settlePlayback(item, before, prev, live, now, o)
	}
	return earnTraffic(item, before, o, now, seconds), live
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
	// DNS is still refused by name. A shared CDN address alone never
	// authorizes a deny pair in connection-only mode.
	pairs := []meter.Pair{}
	if s.usage.local.connectionOnly {
		return pairs, nil, denied
	}
	var hints []lease
	// Preserve the last unambiguous targets for enforcement only. A retained
	// expired DNS answer is never used to bill fresh traffic.
	holds := map[appKey]int64{}
	midnight := quota.NextMidnight(now)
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
		until = min(until, midnight)
		if blocked, boundary := quota.Schedule(a.Policy, now); blocked {
			until = max(until, boundary)
		}
		if a.Policy.DailySeconds > 0 && a.State.Used >= quota.Limits(a.Policy, a.State).Daily {
			until = max(until, midnight)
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
	at := time.Unix(now, 0)
	if d := s.usage.inspect; d != nil {
		for f, conn := range d.tracked {
			if hint, ok := s.usage.flows[f.Pair]; ok && conn.until > now && hint.App != "" && hint.App != conn.app {
				hint.App = ""
				hint.Hold = 0
				hint.Until = max(hint.Until, conn.until)
				s.usage.flows[f.Pair] = hint
			}
		}
	}
	for k, v := range s.usage.flows {
		key := appKey{k.Client, v.App}
		manual := false
		blocked := denied[key]
		if v.App != "" {
			if app, ok := s.index.names[v.App]; ok {
				manual = s.manualDeniedLocked(k.Client, app, at)
				blocked = blocked || manual
			}
		}
		if until := holds[key]; until > now && max(v.Until, v.Hold) >= now {
			v.Hold = until
		} else if manual {
			// Keep a DNS-derived pair enforced while a manual block or
			// category pause is active, and release it after the block ends.
			v.Hold = max(v.Hold, now+manualHoldSeconds)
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
		if blocked {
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
