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
	local     localPlan
	sessions  map[string]localRun
	activity  map[string]activity
	inspect   *inspection
	refresh   chan struct{}
	mu        sync.Mutex
	mode      string
	lan       netip.Prefix
	items     []allowance
	heartbeat int64
	last      int64
	sampleAt  int64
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

func validatePolicy(p quota.Policy) error {
	if observeOnly() {
		return quota.ValidateObservation(p)
	}
	return quota.Validate(p)
}

func (s *service) validateLimits(items []allowance, idx *index) error {
	if len(items) > 256 {
		return errors.New("最多允许 256 条配额")
	}
	if err := s.validateNative(items); err != nil {
		return err
	}
	ids := map[string]bool{}
	taken := map[appKey]bool{}
	for _, a := range items {
		p := a.Policy
		if err := validatePolicy(p); err != nil {
			return err
		}
		if observeOnly() && (a.State.RestUntil != 0 || a.State.Pending || a.State.Deadline != 0 || a.State.Frozen) {
			return errors.New("观察模式不能加载已有的休息或限制状态，请使用独立数据卷")
		}
		if ids[p.ID] {
			return errors.New("配额编号重复")
		}
		ids[p.ID] = true
		if s.isNative(p.ID) {
			continue
		}
		if s.usage != nil && s.usage.local.applies(p) && len(p.Apps) > 500 {
			return errors.New("本地会话计时每条配额最多支持 500 个应用")
		}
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
	q := &usageState{activity: make(map[string]activity), mode: "off", flows: make(map[meter.Pair]lease), refresh: make(chan struct{}, 1)}
	s.usage = q
	if s.demo || s.preview {
		return nil
	}
	if !s.standby() {
		local, err := readLocalPlan()
		if err != nil {
			return err
		}
		q.local = local
	}
	q.sessions = make(map[string]localRun)
	q.lan = netip.MustParsePrefix(s.cfg.Address)
	if os.Getenv("STEWARD_METER_PIPE") == "1" {
		if os.Getenv("STEWARD_INSPECT") == "ndpi" {
			q.inspect = newInspection()
			q.refresh = make(chan struct{}, 1)
		}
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
		return s.validateNative(nil)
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
	if q.mode == "off" && slices.ContainsFunc(s.localQuotas(cp.Items), func(a allowance) bool { return a.Policy.Enabled }) {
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
		if q.local.connectionOnly || s.nativeClient(v.Client) {
			continue
		}
		if max(v.Until, v.Hold) > now {
			q.flows[v.Pair] = v
		}
	}
	q.items = cp.Items
	_, s.quotaDeny = scopeOf(s.localQuotas(q.items), now)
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
	local := s.localQuotas(next)
	pairs, hints, denied := s.destinations(local, now)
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
	connections := s.connectionLimits(now)
	connectionsChanged := q.inspect != nil && !slices.Equal(q.inspect.applied, connections)
	needs := slices.ContainsFunc(local, func(a allowance) bool { return !a.Conflict && a.State.Pending && a.Policy.Enabled })
	if q.socket != nil && (!q.confirmed || needs || connectionsChanged || !slices.Equal(q.applied, pairs) || now-q.checked >= 30) {
		if _, err := os.Stat("/run/gateway-ready"); err != nil || q.last == 0 {
			q.confirmed = false
			return nil
		}
		if err := meter.Replace(q.socket, pairs, connections); err != nil {
			slog.Error("quota confirmation failed", "error", err, "pairs", len(pairs))
			q.err = "内核拦截尚未确认，正在重试"
			q.confirmed = false
			if !errors.Is(err, meter.ErrRejected) {
				// Replace closes the control socket after a transport failure.
				// Retrying on that closed connection can never succeed; let the
				// supervisor restart the gateway with enforcement restored.
				return fmt.Errorf("quota enforcement channel failed: %w", err)
			}
			return nil
		}
		if q.inspect != nil {
			q.inspect.applied = connections
		}
		q.applied = pairs
		q.checked = now
	}
	// A DNS refusal alone is insufficient to confirm a connection-level
	// break when the classifier is unavailable.
	if needs && q.local.connectionOnly && (q.inspect == nil || !q.inspect.ready) {
		q.confirmed = false
		q.err = "连接识别尚未就绪，等待确认阻断"
		return nil
	}
	if needs {
		confirmed := slices.Clone(next)
		for i, a := range confirmed {
			if !a.Conflict && !s.isNative(a.Policy.ID) {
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

// An elapsed session follows its persisted deadline. Heartbeats are only
// durable when entering or leaving a gap, or another field also changes.
func needsCheckpoint(prior, current allowance) bool {
	a, b := prior.State, current.State
	if a.Deadline > 0 && a.Deadline == b.Deadline {
		a.SessionUsed = b.SessionUsed
	}
	if a.LastSample != 0 && b.LastSample != 0 {
		a.LastSample = b.LastSample
	}
	return a != b || prior.Conflict != current.Conflict || prior.MAC != current.MAC
}

func (s *service) advance(batch *meter.Sample, now int64) error {
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	next := slices.Clone(q.items)
	var observedTraffic observed
	var sampleAt int64
	missed := q.socket != nil && q.last > 0 && now-q.last > quota.MaxSampleAge
	if batch != nil {
		if batch.At > 0 && q.sampleAt > 0 && batch.At < q.sampleAt {
			// Out-of-order delivery cannot be attributed without risking a
			// double charge; ignore it instead of manufacturing a gap.
			q.heartbeat = now
			return nil
		}
		s.mu.Lock()
		observedTraffic = s.attribute(*batch, now)
		s.mu.Unlock()
		q.heartbeat = now
		future := batch.At > now+2
		if batch.At <= 0 || future || (q.local.connectionOnly && (q.inspect == nil || !q.inspect.ready)) {
			observedTraffic.valid = false
		}
		if batch.At > 0 && !future && batch.At > q.sampleAt {
			q.sampleAt = batch.At
		}
		q.good = observedTraffic.valid
		if q.good {
			q.last = batch.At
		}
		sampleAt = batch.At
		if batch.At <= 0 || future {
			sampleAt = now
		}
	}
	persist := false
	for i, item := range next {
		if s.isNative(item.Policy.ID) {
			continue
		}
		before := item.State
		switch {
		case batch != nil:
			var live activity
			id := item.Policy.ID
			if item.Policy.Enabled && q.local.applies(item.Policy) {
				var err error
				var r localRun
				r = q.sessions[id]
				item, live, r, err = r.sample(q.local, item, observedTraffic, sampleAt, q.activity[id])
				if err != nil {
					return fmt.Errorf("local session measurement: %w", err)
				}
				q.sessions[id] = r
			} else {
				item, live = samplePolicy(item, observedTraffic, sampleAt, q.activity[id])
			}
			live.rates = q.activity[id].rates.matched(live.At, live.Bytes, sampleAt)
			q.activity[id] = live
		case missed && !before.Gap:
			if r, ok := q.sessions[item.Policy.ID]; ok {
				q.sessions[item.Policy.ID] = r.reset("采样中断，已清除候选")
			}
			item.State = quota.Sample(item.Policy, item.State, now, 0, false)
		default:
			item.State = quota.Tick(item.Policy, item.State, now)
		}
		next[i] = item
		persist = persist || needsCheckpoint(q.items[i], item)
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
	samples := make(chan meter.Sample, 32)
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
	take := func(batch meter.Sample, ok bool) error {
		if !ok {
			return errors.New("traffic sampler closed or returned invalid metadata")
		}
		return s.advance(&batch, time.Now().Unix())
	}
	// Consume already-queued intervals before a timer or refresh tick can
	// synthesize an observation gap. A slow disk or nft update must not turn
	// valid, queued samples into discarded time.
	drain := func() (bool, error) {
		drained := false
		for {
			select {
			case batch, ok := <-samples:
				if err := take(batch, ok); err != nil {
					return drained, err
				}
				drained = true
			default:
				return drained, nil
			}
		}
	}
	var refresh <-chan time.Time
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		if _, err := drain(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-q.refresh:
			if refresh == nil {
				refresh = time.After(20 * time.Millisecond)
			}
		case <-refresh:
			refresh = nil
			if drained, err := drain(); err != nil {
				return err
			} else if drained {
				continue
			}
			if err := s.advance(nil, time.Now().Unix()); err != nil {
				return err
			}
		case <-timer.C:
			if drained, err := drain(); err != nil {
				return err
			} else if drained {
				continue
			}
			if err := s.advance(nil, time.Now().Unix()); err != nil {
				return err
			}
		}
	}
}
