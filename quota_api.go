package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"time"

	"lansteward/internal/quota"
)

type usageView struct {
	Projection     *projection    `json:"projection,omitempty"`
	Traffic        *rateHistory   `json:"traffic,omitempty"`
	TimePlan       *timePlanView  `json:"time_plan,omitempty"`
	Session        *localStatus   `json:"session,omitempty"`
	Native         *nativeStatus  `json:"native,omitempty"`
	Activity       *activity      `json:"activity,omitempty"`
	AppConnections map[string]int `json:"app_connections,omitempty"`
	AppFlows       map[string]int `json:"app_flows,omitempty"`
	FlowCount      int            `json:"flows"`
	Conflict       bool           `json:"conflict"`
	Policy         quota.Policy   `json:"policy"`
	State          quota.State    `json:"state"`
	Reason         string         `json:"reason"`
	Confirmed      bool           `json:"confirmed"`
}
type quotaView struct {
	TimePlans        bool             `json:"time_plans,omitempty"`
	Standby          bool             `json:"standby,omitempty"`
	ObserveOnly      bool             `json:"observe_only,omitempty"`
	Standalone       bool             `json:"standalone,omitempty"`
	LocalSessionMode string           `json:"local_session_mode,omitempty"`
	ConnectionOnly   bool             `json:"local_connection_only,omitempty"`
	SampleSeconds    int              `json:"sample_seconds"`
	Inspection       inspectionStatus `json:"inspection"`
	ServerTime       int64            `json:"server_time"`
	Mode             string           `json:"mode"`
	Meter            string           `json:"meter"`
	Healthy          bool             `json:"healthy"`
	LastSample       int64            `json:"last_sample"`
	Error            string           `json:"error"`
	Clients          []string         `json:"clients"`
	Apps             []string         `json:"apps"`
	Policies         []usageView      `json:"policies"`
}

func (s *service) usageView() quotaView {
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now().Unix()
	s.mu.Lock()
	idx := s.index
	s.mu.Unlock()
	v := quotaView{TimePlans: !observeOnly(), Standby: s.standby(), ObserveOnly: observeOnly(), Standalone: standalone(), LocalSessionMode: q.local.Mode, ConnectionOnly: q.local.connectionOnly, SampleSeconds: quota.SampleSeconds, ServerTime: now, Mode: "gateway", Meter: q.mode, Clients: s.cfg.Clients, Policies: []usageView{}, Error: q.err, LastSample: q.last}
	if s.demo || s.preview {
		v.Mode = "preview"
	}
	for name := range idx.domains {
		v.Apps = append(v.Apps, name)
	}
	slices.Sort(v.Apps)
	v.Healthy = q.mode != "off" && q.good && q.last <= now && now-q.last <= quota.MaxSampleAge && q.err == ""
	if v.Standby {
		v.Healthy = q.err == ""
	}
	if q.mode == "off" && len(s.native) > 0 && len(s.native) == len(s.cfg.Clients) {
		v.Healthy = q.err == ""
		for _, n := range s.native {
			v.Healthy = v.Healthy && n.view.Ready && n.view.Confirmed
			v.LastSample = max(v.LastSample, n.view.LastSample)
		}
	}
	if q.local.connectionOnly && (q.inspect == nil || !q.inspect.ready) {
		v.Healthy = false
		v.Error = "连接识别未就绪，未识别连接暂时放行"
	}
	if d := q.inspect; d != nil {
		v.Inspection = inspectionStatus{Enabled: true, Ready: d.ready, Identified: d.identified, Denied: len(d.applied)}
		for _, x := range d.tracked {
			if x.app != "" && x.until > now {
				v.Inspection.Tracked++
			}
		}
	}
	for _, a := range q.items {
		a.State = quota.Tick(a.Policy, a.State, now)
		timer := s.timerFor(a.Policy.ID)
		var plan *timePlanView
		if !v.ObserveOnly {
			plan = planView(a, timer, idx, now)
		}
		reason := quota.Reason(a.Policy, a.State, now)
		active := reason != "" && q.confirmed && !a.State.Pending && !a.Conflict
		var native *nativeStatus
		if timer != nil {
			view := timer.status(now)
			native = &view
			active = reason != "" && !a.State.Pending && view.Confirmed && view.Enabled
		}
		var appFlows, appConnections map[string]int
		count := 0
		if native == nil && active && !s.preview && !s.demo && q.socket != nil {
			if d := q.inspect; d != nil {
				appConnections = make(map[string]int, len(a.Policy.Apps))
				for _, name := range a.Policy.Apps {
					appConnections[name] = 0
				}
				for _, f := range d.applied {
					name := d.tracked[f].app
					if _, ok := appConnections[name]; ok && slices.Contains(a.Policy.Clients, f.Client) {
						appConnections[name]++
					}
				}
			}
			appFlows = make(map[string]int, len(a.Policy.Apps))
			for _, name := range a.Policy.Apps {
				appFlows[name] = 0
			}
			s.mu.Lock()
			for _, p := range q.applied {
				name := q.flows[p].App
				if _, ok := appFlows[name]; ok && slices.Contains(a.Policy.Clients, p.Client) {
					appFlows[name]++
					count++
				}
			}
			s.mu.Unlock()
		}
		var live *activity
		if item, ok := q.activity[a.Policy.ID]; ok && a.Policy.Enabled && !s.preview && !s.demo && (native != nil || q.mode != "off") {
			live = &item
		}
		var session *localStatus
		if native == nil {
			session = q.sessions[a.Policy.ID].status(q.local, a.Policy)
			if q.local.connectionOnly && !v.Inspection.Ready {
				active = false
			}
		}
		row := usageView{TimePlan: plan, Session: session, Native: native, Activity: live, AppConnections: appConnections, AppFlows: appFlows, FlowCount: count, Conflict: a.Conflict, Policy: a.Policy, State: a.State, Reason: reason, Confirmed: active}
		if a.Policy.Enabled && !a.Conflict && !s.demo && !s.preview && !v.Standby {
			if timer != nil {
				if native.Online && native.Ready && native.Confirmed {
					row.Traffic = timer.traffic.rates
					row.Projection = row.displayClock(now, timer.meter.run.projectFrom)
				}
			} else if live != nil && v.Healthy {
				row.Traffic = live.rates
				row.Projection = row.displayClock(now, q.sessions[a.Policy.ID].projectFrom)
			}
		}
		v.Policies = append(v.Policies, row)
		if native != nil {
			continue
		}
		if a.Conflict && a.Policy.Enabled {
			v.Healthy = false
			v.Error = "检测到 MAC 地址冲突，已暂停对应设备的配额执行，请核对固定地址"
		}
		if a.State.Gap && a.Policy.Enabled {
			v.Healthy = false
			if v.Error == "" {
				v.Error = "采样存在缺口或设备地址归属冲突，已跳过不可信时段"
			}
		}
	}
	return v
}

func (s *service) editQuota(change quotaChange) error {
	n := s.timerFor(change.policy.ID)
	if n == nil {
		return s.commitEdit(change)
	}
	n.op.Lock()
	defer n.op.Unlock()
	if n.pendingEdit != nil {
		return errors.New("正在核对上一次爱快规则保存结果，请稍后刷新")
	}
	if err := s.commitEdit(change); err != nil {
		return err
	}
	if err := s.syncNative(context.Background(), n); err != nil {
		return errors.New("配额已保存，爱快状态尚未确认，正在重试，请刷新核对")
	}
	return nil
}

func (s *service) commitEdit(change quotaChange) error {
	action, p, restUntil := change.action, change.policy, change.until
	q := s.usage
	if !s.isNative(p.ID) && q.mode == "off" && !s.demo && !s.preview {
		return errors.New("当前未启用流量采集，请检查网关的 STEWARD_METER 设置")
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now().Unix()
	next := slices.Clone(q.items)
	pos := slices.IndexFunc(next, func(a allowance) bool { return a.Policy.ID == p.ID })
	if pos < 0 && (p.ID != "" || action != "save") {
		return errors.New("找不到配额，请刷新")
	}
	n := s.timerFor(p.ID)
	if pos >= 0 {
		next[pos].State = quota.Tick(next[pos].Policy, next[pos].State, now)
	}
	if change.version != "" && (pos < 0 || change.version != planVersion(next[pos], n)) {
		return errors.New("配额、应用范围或奖惩记录已变化，请刷新后重新核对")
	}
	if pos >= 0 && action == "save" {
		old := next[pos]
		if p.Plan == nil {
			// Older clients may still edit ordinary limits without a plan field.
			p.Plan = old.Policy.Plan
		} else if change.version == "" && !reflect.DeepEqual(p.Plan, old.Policy.Plan) {
			return errors.New("修改时段或奖励需要提供当前配额版本，请刷新")
		}
		if !slices.Equal(old.Policy.Clients, p.Clients) && (old.Policy.Plan != nil || old.State.Rewards != nil) {
			return errors.New("已配置计划或有奖惩记录，请为其他设备单独创建配额")
		}
		if p.DailySeconds == 0 && (old.State.PenaltySeconds(old.State.Day) > 0 || old.State.PenaltySeconds(quota.Tomorrow(now)) > 0) {
			return errors.New("取消每日总额前请先撤销今天和明天的扣时")
		}
		if old.Conflict && !reflect.DeepEqual(old.Policy.Plan, p.Plan) {
			return errors.New("设备身份冲突，请先核对地址")
		}
	}
	if s.isNative(p.ID) && pos >= 0 {
		old := next[pos].Policy
		if action == "delete" || action == "save" && (!slices.Equal(old.Apps, p.Apps) || !slices.Equal(old.Clients, p.Clients) || old.VideoApp != "" && old.Clock != p.Clock || old.VideoApp != p.VideoApp) {
			return errors.New("爱快绑定的设备、协议和已有视频估算应用不可在本地修改或删除")
		}
	}
	resetMeter := true
	switch action {
	case "save":
		if pos < 0 {
			p.ID = rand.Text()
		}
		if err := validatePolicy(p); err != nil {
			return err
		}
		if p.Plan != nil && p.Enabled {
			if err := validateRewardApps(p, rewardApps(p, n, s.index)); err != nil {
				return err
			}
		}
		if pos < 0 {
			next = append(next, allowance{Policy: p, State: quota.Tick(p, quota.State{}, now)})
		} else {
			old := next[pos]
			if !slices.Equal(old.Policy.Clients, p.Clients) {
				next[pos].MAC = ""
				next[pos].Conflict = false
			}
			next[pos].State = quota.Reconfigure(old.Policy, p, old.State, now)
			next[pos].Policy = p
		}
	case "reward", "revoke", "penalty", "revoke-penalty":
		a := next[pos]
		if observeOnly() || a.Conflict || change.version == "" || n != nil && !n.view.Confirmed {
			return errors.New("仅可为身份和限制状态已核对的正式配额调整奖惩")
		}
		var err error
		switch action {
		case "reward":
			next[pos].State, err = quota.Give(a.Policy, a.State, now, change.award)
		case "revoke":
			next[pos].State, err = quota.Revoke(a.Policy, a.State, now, change.day, change.revokeID)
		case "penalty":
			next[pos].State, err = quota.Deduct(a.Policy, a.State, now, change.deduction)
		case "revoke-penalty":
			next[pos].State, err = quota.RevokePenalty(a.Policy, a.State, now, change.day, change.revokeID)
		}
		if err != nil {
			return err
		}
		// A credit that leaves access unchanged must not discard a valid
		// in-flight confirmation or the device's comparison history.
		resetMeter = quota.Reason(a.Policy, a.State, now) != quota.Reason(a.Policy, next[pos].State, now)
	case "resume":
		a := next[pos]
		confirmed := q.confirmed && !a.Conflict
		if n := s.timerFor(p.ID); n != nil {
			confirmed = n.view.Confirmed && n.view.Enabled
		}
		if !confirmed {
			return errors.New("当前限制状态未确认，请刷新后再试")
		}
		state, err := quota.EndRest(a.Policy, a.State, restUntil, now)
		if err != nil {
			return err
		}
		next[pos].State = state
	case "delete":
		next = slices.Delete(next, pos, pos+1)
	case "rest":
		a := next[pos]
		if !a.Policy.Enabled || a.Policy.SessionSeconds == 0 || quota.Reason(a.Policy, a.State, now) != "" {
			return errors.New("当前配额不可提前休息")
		}
		next[pos].State = quota.Rest(a.Policy, a.State, now)
	default:
		return errors.New("不支持的配额操作")
	}
	if err := s.validateLimits(next, s.index); err != nil {
		return err
	}
	if err := s.reconcile(next, now, true); err != nil {
		return err
	}
	if !resetMeter {
		return nil
	}
	if n := s.timerFor(p.ID); n != nil {
		n.meter = nativeMeter{}
		n.nextPoll = time.Time{}
	}
	if action != "resume" && action != "rest" {
		delete(q.sessions, p.ID)
		delete(q.activity, p.ID)
	}
	if action == "resume" || action == "rest" {
		if r, ok := q.sessions[p.ID]; ok {
			q.sessions[p.ID] = r.reset("已清除待确认区间")
		}
		if a, ok := q.activity[p.ID]; ok {
			a.anchor, a.PendingSeconds = 0, 0
			q.activity[p.ID] = a
		}
	}
	if !s.isNative(p.ID) && action == "resume" && !q.confirmed {
		return errors.New("休息已结束，网关尚未确认更新拦截规则，请刷新核对")
	}
	return nil
}

func (s *service) quotasHTTP(w http.ResponseWriter, r *http.Request) {
	if s.usage == nil {
		http.Error(w, "配额未初始化", 503)
		return
	}
	if r.Method == http.MethodPost {
		action := r.PathValue("action")
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		d.DisallowUnknownFields()
		change, err := readChange(action, d)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if d.Decode(new(any)) != io.EOF {
			http.Error(w, "配额请求包含多余内容", 400)
			return
		}
		if err := s.editQuota(change); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	send(w, s.usageView())
}
