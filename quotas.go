package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"lansteward/internal/meter"
	"lansteward/internal/quota"
)

const quotaFile = ".state/quotas.json"

type allowance struct {
	Conflict bool         `json:"conflict,omitempty"`
	Policy   quota.Policy `json:"policy"`
	State    quota.State  `json:"state"`
	MAC      string       `json:"mac,omitempty"`
}

type checkpoint struct {
	Items []allowance `json:"items"`
	Hints []lease     `json:"hints"`
}

type usageState struct {
	mu        sync.Mutex
	mode      string
	lan       netip.Prefix
	items     []allowance
	heartbeat int64
	last      int64
	good      bool
	confirmed bool
	err       string
	socket    net.Conn
	applied   []meter.Pair
	checked   int64
	// flows and overflow are owned by service.mu to keep DNS independent of disk and IPC.
	flows    map[meter.Pair]lease
	overflow bool
}

func (s *service) validateLimits(items []allowance, idx *index) error {
	if len(items) > 256 {
		return errors.New("最多允许 256 条配额")
	}
	ids := map[string]bool{}
	taken := map[appKey]bool{}
	for _, a := range items {
		p := a.Policy
		if err := quota.Validate(p); err != nil {
			return err
		}
		if ids[p.ID] {
			return errors.New("配额编号重复")
		}
		ids[p.ID] = true
		for _, c := range p.Clients {
			if !slices.Contains(s.cfg.Clients, c) {
				return errors.New("配额中有未接入的设备，请核对客户名单")
			}
			for _, app := range p.Apps {
				if len(idx.domains[app]) == 0 {
					return errors.New("配额包含已移除或没有可执行域名的应用")
				}
				key := appKey{c, app}
				if taken[key] {
					return errors.New("同一设备的同一应用只能加入一条配额")
				}
				taken[key] = true
			}
		}
	}
	return nil
}

func (s *service) initQuotas() error {
	q := &usageState{mode: "off", flows: make(map[meter.Pair]lease)}
	s.usage = q
	if s.demo || s.preview {
		return nil
	}
	q.lan = netip.MustParsePrefix(s.cfg.Address)
	if os.Getenv("STEWARD_METER_PIPE") == "1" {
		q.mode = os.Getenv("STEWARD_METER")
		if q.mode == "" {
			q.mode = "packet"
		}
		var err error
		q.socket, err = meter.Connect()
		if err != nil {
			return err
		}
	}
	data, err := os.ReadFile(quotaFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var cp checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return fmt.Errorf("restore quota snapshot: %w", err)
	}
	if err := s.validateLimits(cp.Items, s.index); err != nil {
		return err
	}
	if q.mode == "off" && slices.ContainsFunc(cp.Items, func(a allowance) bool { return a.Policy.Enabled }) {
		return errors.New("enabled quotas require the gateway traffic meter")
	}
	now := time.Now().Unix()
	for i, a := range cp.Items {
		cp.Items[i].State = quota.Restart(a.Policy, a.State, now)
	}
	if len(cp.Hints) > meter.MaxPairs {
		return errors.New("quota snapshot exceeds flow limit")
	}
	for _, v := range cp.Hints {
		ip, err := netip.ParseAddr(v.Remote)
		if err != nil || !meter.ValidRemote(ip, q.lan) || !slices.Contains(s.cfg.Clients, v.Client) {
			return errors.New("invalid retained destination")
		}
		if max(v.Until, v.Hold) > now {
			q.flows[v.Pair] = v
		}
	}
	q.items = cp.Items
	_, s.quotaDeny = scopeOf(q.items, now)
	return nil
}

func (s *service) saveQuota(items []allowance, hints []lease) error {
	if s.demo || s.preview {
		return nil
	}
	if err := writePrivate(quotaFile, checkpoint{items, hints}); err != nil {
		slog.Error("quota checkpoint failed", "error", err)
		return errors.New("配额保存失败，请检查数据卷权限和空间")
	}
	return nil
}

// Save the intent before touching the kernel. A pending break starts only on
// readback, even if the meter is temporarily silent. Caller holds usage.mu.
func (s *service) reconcile(next []allowance, now int64, save bool) error {
	q := s.usage
	pairs, hints, denied := s.destinations(next, now)
	if save {
		if err := s.saveQuota(next, hints); err != nil {
			q.err = err.Error()
			return err
		}
	}
	q.items = next
	s.mu.Lock()
	s.quotaDeny = denied
	s.mu.Unlock()
	needs := slices.ContainsFunc(next, func(a allowance) bool { return !a.Conflict && a.State.Pending && a.Policy.Enabled })
	if q.socket != nil && (!q.confirmed || needs || !slices.Equal(q.applied, pairs) || now-q.checked >= 30) {
		if _, err := os.Stat("/run/gateway-ready"); err != nil || q.last == 0 {
			q.confirmed = false
			return nil
		}
		if err := meter.Replace(q.socket, pairs); err != nil {
			slog.Error("quota confirmation failed", "error", err, "pairs", len(pairs))
			q.err = "内核拦截尚未确认，正在重试"
			q.confirmed = false
			return nil
		}
		q.applied = pairs
		q.checked = now
	}
	if needs {
		confirmed := slices.Clone(next)
		for i, a := range confirmed {
			if !a.Conflict {
				ackAt := now
				if q.socket != nil {
					ackAt = time.Now().Unix()
				}
				confirmed[i].State = quota.Confirm(a.Policy, a.State, ackAt)
			}
		}
		if err := s.saveQuota(confirmed, hints); err != nil {
			q.err = err.Error()
			q.confirmed = false
			return err
		}
		q.items = confirmed
	}
	q.confirmed = true
	q.err = ""
	return nil
}

func (s *service) advance(batch *meter.Sample, now int64) error {
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	next := slices.Clone(q.items)
	var observedTraffic observed
	missed := q.socket != nil && q.last > 0 && now-q.last > 7
	if batch != nil {
		s.mu.Lock()
		observedTraffic = s.attribute(*batch, now)
		s.mu.Unlock()
		q.heartbeat = now
		if batch.At <= 0 || batch.At < now-2 || batch.At > now+1 {
			observedTraffic.valid = false
		}
		q.good = observedTraffic.valid
		if q.good {
			q.last = batch.At
		}
	}
	persist := false
	for i, item := range next {
		before := item.State
		switch {
		case batch != nil:
			sampleAt := now
			if observedTraffic.valid {
				sampleAt = batch.At
			}
			item = samplePolicy(item, observedTraffic, sampleAt)
		case missed && !before.Gap:
			item.State = quota.Sample(item.Policy, item.State, now, 0, false)
		default:
			item.State = quota.Tick(item.Policy, item.State, now)
		}
		next[i] = item
		a, b := before, item.State
		// An elapsed window derives current usage from its persisted deadline.
		if a.Deadline > 0 && a.Deadline == b.Deadline {
			a.SessionUsed = b.SessionUsed
		}
		if a != b || item.Conflict != q.items[i].Conflict || item.MAC != q.items[i].MAC {
			persist = true
		}
	}
	if err := s.reconcile(next, now, persist); err != nil {
		return err
	}
	if q.socket != nil && q.heartbeat > 0 && now-q.heartbeat > 20 {
		return errors.New("traffic sampler heartbeat expired")
	}
	return nil
}

func (s *service) runQuotas(ctx context.Context) error {
	q := s.usage
	if q.socket == nil && !s.demo && !s.preview {
		<-ctx.Done()
		return nil
	}
	samples := make(chan meter.Sample, 1)
	if q.socket != nil {
		defer q.socket.Close()
		go func() {
			defer close(samples)
			scan := bufio.NewScanner(os.Stdin)
			scan.Buffer(make([]byte, 4096), 2<<20)
			for scan.Scan() {
				var m meter.Sample
				if err := json.Unmarshal(scan.Bytes(), &m); err != nil {
					return
				}
				select {
				case samples <- m:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case batch, ok := <-samples:
			if !ok {
				return errors.New("traffic sampler closed or returned invalid metadata")
			}
			if err := s.advance(&batch, time.Now().Unix()); err != nil {
				return err
			}
		case <-timer.C:
			if err := s.advance(nil, time.Now().Unix()); err != nil {
				return err
			}
		}
	}
}
