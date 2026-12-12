package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"lansteward/internal/quota"
)

type usageView struct {
	FlowCount int          `json:"flows"`
	Conflict  bool         `json:"conflict"`
	Policy    quota.Policy `json:"policy"`
	State     quota.State  `json:"state"`
	Reason    string       `json:"reason"`
	Confirmed bool         `json:"confirmed"`
}
type quotaView struct {
	ServerTime int64       `json:"server_time"`
	Mode       string      `json:"mode"`
	Meter      string      `json:"meter"`
	Healthy    bool        `json:"healthy"`
	LastSample int64       `json:"last_sample"`
	Error      string      `json:"error"`
	Clients    []string    `json:"clients"`
	Apps       []string    `json:"apps"`
	Policies   []usageView `json:"policies"`
}

func (s *service) usageView() quotaView {
	q := s.usage
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now().Unix()
	s.mu.Lock()
	idx := s.index
	s.mu.Unlock()
	v := quotaView{ServerTime: now, Mode: "gateway", Meter: q.mode, Clients: s.cfg.Clients, Policies: []usageView{}, Error: q.err, LastSample: q.last}
	if s.demo || s.preview {
		v.Mode = "preview"
	}
	for name := range idx.domains {
		v.Apps = append(v.Apps, name)
	}
	slices.Sort(v.Apps)
	v.Healthy = q.mode != "off" && q.good && q.last <= now && now-q.last <= 7 && q.err == ""
	for _, a := range q.items {
		reason := quota.Reason(a.Policy, a.State, now)
		count := 0
		s.mu.Lock()
		for _, p := range q.applied {
			if slices.Contains(a.Policy.Clients, p.Client) && slices.Contains(a.Policy.Apps, q.flows[p].App) {
				count++
			}
		}
		s.mu.Unlock()
		active := reason != "" && q.confirmed && !a.State.Pending && !a.Conflict && (a.State.RestUntil > now || a.Policy.DailySeconds > 0 && a.State.Used >= a.Policy.DailySeconds)
		v.Policies = append(v.Policies, usageView{FlowCount: count, Conflict: a.Conflict, Policy: a.Policy, State: a.State, Reason: reason, Confirmed: active})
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

func (s *service) editQuota(action string, p quota.Policy) error {
	q := s.usage
	if q.mode == "off" && !s.demo && !s.preview {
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
	switch action {
	case "save":
		if pos < 0 {
			p.ID = rand.Text()
		}
		if err := quota.Validate(p); err != nil {
			return err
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
	return s.reconcile(next, now, true)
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
		var p quota.Policy
		if action == "save" {
			if d.Decode(&p) != nil {
				http.Error(w, "请检查配额字段", 400)
				return
			}
		} else {
			var input struct {
				ID string `json:"id"`
			}
			if d.Decode(&input) != nil || input.ID == "" {
				http.Error(w, "缺少配额编号", 400)
				return
			}
			p.ID = input.ID
		}
		if d.Decode(new(any)) != io.EOF {
			http.Error(w, "配额请求包含多余内容", 400)
			return
		}
		if err := s.editQuota(action, p); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	}
	send(w, s.usageView())
}
