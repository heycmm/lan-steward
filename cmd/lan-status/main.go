// Command lan-status emits only aggregate counters and allowlisted status labels.
// It reads the Unix console and keeps the active log plus two rotated files.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	limits "lansteward/internal/quota"
)

const (
	consoleSocket = "/run/console/steward.sock"
	host          = "127.0.0.1:8788"
	output        = "/logs/lan-steward.log"
	maxSize       = 2 << 20
)

var beijing = time.FixedZone("北京时间", 8*3600)

type counters struct{ Queries, Refused int64 }
type state struct {
	GatewayRevision string `json:"gateway_revision"`
	Clients         []string
	Client          string
	Rows            []counters
}
type quota struct {
	Plan   *limits.Balance `json:"time_plan"`
	Native *struct{ Ready, Confirmed bool }
	Policy struct {
		Enabled bool
		Daily   int64 `json:"daily_seconds"`
		Session int64 `json:"session_seconds"`
		Clock   string
	}
	State struct {
		Used, Gaps, Deadline int64
		SessionUsed          int64 `json:"session_used"`
		RestUntil            int64 `json:"rest_until"`
	}
	Confirmed, Conflict bool
	Reason              string
}
type quotas struct {
	ServerTime  int64 `json:"server_time"`
	Mode, Meter string
	Healthy     bool
	Last        int64 `json:"last_sample"`
	Policies    []quota
}
type job struct {
	ID, Status, NextAt string
	Running, Enabled   bool
}
type updates struct {
	Managed  bool
	Revision int64
	Jobs     []job
}
type snapshot struct {
	gatewayRevision string
	dns             counters
	q               quotas
	rules           updates
	at              time.Time
}

func client(socket string) *http.Client {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	return &http.Client{
		Timeout:       4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		}},
	}
}

// Never return an HTTP error, response body, or query string to the logger.
func get[T any](ctx context.Context, c *http.Client, path string) (T, error) {
	var data T
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/api/"+path, nil)
	if err != nil {
		return data, errors.New("请求参数无效")
	}
	resp, err := c.Do(req)
	if err != nil {
		return data, errors.New("控制台连接失败或超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return data, fmt.Errorf("控制台 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if err != nil || len(body) > 2<<20 || json.Unmarshal(body, &data) != nil {
		return data, errors.New("状态数据无效或超限")
	}
	return data, nil
}

func collect(parent context.Context, c *http.Client) (snapshot, error) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	var s snapshot
	first, err := get[state](ctx, c, "state")
	if err != nil {
		return s, err
	}
	if len(first.Clients) == 0 || len(first.Clients) > 256 || first.Clients[0] != first.Client {
		return s, errors.New("设备统计结构不完整")
	}
	s.gatewayRevision = first.GatewayRevision
	for i, ip := range first.Clients {
		item := first
		if i > 0 {
			item, err = get[state](ctx, c, "state?client="+url.QueryEscape(ip))
			if err != nil {
				return s, err
			}
		}
		if item.GatewayRevision != first.GatewayRevision {
			return s, errors.New("网关版本已变化")
		}
		if item.Client != ip || item.Rows == nil {
			return s, errors.New("设备统计已变化")
		}
		for _, r := range item.Rows {
			if r.Queries < 0 || r.Refused < 0 || r.Refused > r.Queries {
				return s, errors.New("DNS 计数无效")
			}
			s.dns.Queries += r.Queries
			s.dns.Refused += r.Refused
		}
	}
	s.q, err = get[quotas](ctx, c, "quotas")
	if err != nil {
		return s, err
	}
	s.at = time.Now().In(beijing)
	if s.q.ServerTime > 0 {
		s.at = time.Unix(s.q.ServerTime, 0).In(beijing)
	}
	s.rules, err = get[updates](ctx, c, "updates")
	if err != nil {
		return s, err
	}
	if s.q.Policies == nil || s.rules.Jobs == nil {
		return s, errors.New("配额或订阅状态缺失")
	}
	return s, nil
}

func clock(seconds int64) string {
	seconds = max(seconds, 0)
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}
func until(when int64, now time.Time) string {
	return clock(when-now.Unix()) + "（" + time.Unix(when, 0).In(beijing).Format("01-02 15:04:05") + " 到期）"
}

func usage(a quota, now time.Time) string {
	p, v := a.Policy, a.State
	daily, session := p.Daily, p.Session
	if a.Plan != nil {
		daily, session = a.Plan.Daily, a.Plan.Session
	}
	balance := "今日活跃 " + clock(v.Used)
	if p.Daily > 0 {
		left := max(0, daily-v.Used)
		if a.Plan != nil && a.Plan.Remaining != nil {
			left = *a.Plan.Remaining
		}
		balance += "/" + clock(daily) + " · 全天剩余 " + clock(left)
	} else {
		balance += "/不限"
	}
	if b := a.Plan; b != nil {
		if b.DailyBonus > 0 {
			balance += " · 全天加时 +" + clock(b.DailyBonus)
		}
		if b.Penalty > 0 {
			balance += " · 今日扣时 -" + clock(b.Penalty)
		}
		if b.SessionBonus > 0 {
			balance += " · 本段加时 +" + clock(b.SessionBonus)
		}
		if b.TomorrowPenalty > 0 {
			balance += " · 明日扣时 -" + clock(b.TomorrowPenalty) + "，总额 " + clock(b.TomorrowDaily)
		}
	}
	phase := "仅日限额"
	switch {
	case !p.Enabled:
		phase = "已停用"
	case a.Conflict:
		phase = "地址归属冲突"
	case a.Reason == "daily":
		end := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, beijing)
		phase = "每日上限已到，重置倒计时 " + until(end.Unix(), now)
	case a.Reason == "rest" && v.RestUntil > 0:
		phase = "休息剩余 " + until(v.RestUntil, now)
	case a.Reason == "rest":
		phase = "等待开始休息"
	case a.Reason == "schedule":
		phase = "当前时段禁用"
	case v.Deadline > 0:
		phase = "分段倒计时 " + until(v.Deadline, now) + " · 本段总额 " + clock(session)
	case session > 0 && p.Clock == "traffic":
		phase = "本段活跃 " + clock(v.SessionUsed) + "/" + clock(session)
	case session > 0:
		phase = "等待首次达标 · 本段总额 " + clock(session)
	}
	if p.Enabled && a.Reason != "" {
		if a.Confirmed {
			phase += " 已确认"
		} else {
			phase += " 待确认"
		}
	}
	return fmt.Sprintf("%s · %s · 缺口 %d 次", balance, phase, v.Gaps)
}
func subscription(u updates) string {
	if !u.Managed {
		return "未托管"
	}
	for _, j := range u.Jobs {
		if j.ID != "subscribe" {
			continue
		}
		result := "未知"
		switch j.Status {
		case "idle":
			result = "尚未运行"
		case "success":
			result = "成功"
		case "failed":
			result = "失败"
		case "running":
			result = "执行中"
		}
		if j.Running {
			result = "执行中"
		}
		if !j.Enabled {
			return "定时关闭 · " + result
		}
		if next, err := time.Parse(time.RFC3339, j.NextAt); err == nil {
			return result + " · 下次 " + next.In(beijing).Format("01-02 15:04")
		}
		return result + " · 定时开启"
	}
	return "任务缺失"
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

func summary(s, prior snapshot) string {
	health := "异常"
	if s.q.Healthy {
		health = "正常"
	}
	switch s.q.Meter {
	case "packet":
		health = "数据包 " + health
	case "ebpf":
		health = "eBPF " + health
	case "off":
		health = "已关闭"
		native, ready := 0, true
		for _, a := range s.q.Policies {
			if a.Native != nil {
				native++
				ready = ready && a.Native.Ready && a.Native.Confirmed
			}
		}
		if native > 0 {
			health = "爱快待核对"
			if ready && s.q.Healthy {
				health = "爱快正常"
			}
			if native < len(s.q.Policies) {
				health += " · 本地计量已关闭"
			}
		}
	default:
		health = "未知"
	}
	if s.q.Mode == "preview" {
		health = "预览，不计时"
	}
	age := "暂无"
	if s.q.Last > 0 {
		age = fmt.Sprintf("%d 秒", max(0, s.at.Unix()-s.q.Last))
	}
	delta := "首样"
	if !prior.at.IsZero() {
		if s.at.YearDay() != prior.at.YearDay() || s.dns.Queries < prior.dns.Queries || s.dns.Refused < prior.dns.Refused {
			delta = "计数重置"
		} else {
			delta = fmt.Sprintf("%d", s.dns.Queries-prior.dns.Queries)
		}
	}
	// This is the gateway's identity, never the logger's own build.
	revision := "未标记"
	if commitID.MatchString(s.gatewayRevision) {
		revision = s.gatewayRevision[:12]
	}
	parts := []string{
		fmt.Sprintf("计量 %s · 距采样 %s", health, age),
		"网关版本 " + revision,
		fmt.Sprintf("DNS 今日总数 %d · 新增 %s · 拦截 %d", s.dns.Queries, delta, s.dns.Refused),
	}
	if len(s.q.Policies) == 0 {
		parts = append(parts, "未设置使用配额")
	}
	for i, a := range s.q.Policies {
		parts = append(parts, fmt.Sprintf("配额 %d · %s", i+1, usage(a, s.at)))
	}
	parts = append(parts, fmt.Sprintf("签名规则版本 %d · 订阅 %s", s.rules.Revision, subscription(s.rules)))
	return strings.Join(parts, " | ")
}

func appendLog(path, line string) error {
	if len(line) > maxSize {
		return errors.New("摘要超出文件限制")
	}
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info != nil {
		if !info.Mode().IsRegular() {
			return errors.New("日志路径不是普通文件")
		}
		if info.Size()+int64(len(line)) > maxSize {
			if err := os.Rename(path+".1", path+".2"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.Rename(path, path+".1"); err != nil {
				return err
			}
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}
func emit(at time.Time, text string) error {
	line := "北京时间 " + at.In(beijing).Format("2006-01-02 15:04:05") + " | " + text + "\n"
	if _, err := io.WriteString(os.Stdout, line); err != nil {
		return err
	}
	return appendLog(output, line)
}
func run(ctx context.Context) error {
	c := client(consoleSocket)
	defer c.CloseIdleConnections()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var prior snapshot
	for {
		for attempt := 1; attempt <= 3; attempt++ {
			current, err := collect(ctx, c)
			if ctx.Err() != nil {
				return nil
			}
			if err == nil {
				if err := emit(current.at, summary(current, prior)); err != nil {
					return err
				}
				prior = current
				break
			}
			if err := emit(time.Now(), fmt.Sprintf("告警 · %s · 本轮第 %d/3 次读取失败", err, attempt)); err != nil {
				return err
			}
			if attempt < 3 {
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(time.Duration(attempt) * time.Second):
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "日志输出失败，请检查日志目录写入权限与磁盘空间")
		os.Exit(1)
	}
}
