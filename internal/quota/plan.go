package quota

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A date overrides the weekly schedule for its Beijing calendar day.
// On days with no applicable window the ordinary quota applies all day.
type Period struct {
	Date     string `json:"date,omitempty"`
	Weekdays []int  `json:"weekdays,omitempty"`
	Start    int    `json:"start_minute"`
	End      int    `json:"end_minute"`
}

type Plan struct {
	Mode    string       `json:"mode"`
	Windows []Period     `json:"windows"`
	Rules   []RewardRule `json:"rules"`
	Cap     int64        `json:"cap_seconds"`
}

type RewardRule struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Enabled   bool   `json:"enabled"`
	Period    Period `json:"period"`
	App       string `json:"app"`
	Threshold int64  `json:"threshold_seconds"`
	Seconds   int64  `json:"seconds"`
	Target    string `json:"target"`
}

const (
	Daily      = "daily"
	Session    = "session"
	Both       = "both"
	defaultCap = 3600
)

var validKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func validText(v string, limit int) bool {
	return v != "" && strings.TrimSpace(v) == v && strings.IndexFunc(v, unicode.IsControl) < 0 && utf8.RuneCountInString(v) <= limit
}

func (w Period) validate() error {
	if w.Start < 0 || w.Start >= w.End || w.End > 1440 {
		return errors.New("开始时间应早于结束时间，跨天请按零点分为两段")
	}
	if w.Date != "" {
		if _, err := time.Parse(time.DateOnly, w.Date); err != nil || len(w.Weekdays) != 0 {
			return errors.New("请指定一个有效日期或重复星期，两者不能同时选择")
		}
		return nil
	}
	if len(w.Weekdays) == 0 {
		return errors.New("请选择至少一个星期或指定日期")
	}
	var days [8]bool
	for _, d := range w.Weekdays {
		if d < 1 || d > 7 || days[d] {
			return errors.New("重复星期应为不重复的 1 到 7")
		}
		days[d] = true
	}
	return nil
}

func (w Period) overlaps(other Period) bool {
	if w.Date != other.Date || w.Start >= other.End || other.Start >= w.End {
		return false
	}
	return w.Date != "" || slices.ContainsFunc(w.Weekdays, func(day int) bool { return slices.Contains(other.Weekdays, day) })
}

func BonusCap(p Policy) int64 {
	if p.Plan != nil {
		return p.Plan.Cap
	}
	return defaultCap
}

func validateAward(p Policy, seconds int64, target, title string) error {
	switch {
	case !validText(title, 40):
		return errors.New("请填写 1 到 40 个字的奖励名称或原因")
	case seconds < 60 || seconds%60 != 0 || seconds > BonusCap(p):
		return errors.New("奖励须为整分钟且不能超过每日加时上限")
	case target != Daily && target != Session && target != Both:
		return errors.New("请选择延长今日总额、本段或两者")
	case target != Session && (p.DailySeconds == 0 || p.DailySeconds+seconds > daySeconds):
		return errors.New("请先设置每日额度，加时后不得超过 24 小时")
	case target != Daily && (p.SessionSeconds == 0 || p.SessionSeconds+seconds > daySeconds):
		return errors.New("请先设置单次时长，加时后不得超过 24 小时")
	}
	return nil
}

func validatePlan(p Policy) error {
	plan := p.Plan
	if plan == nil {
		return nil
	}
	if plan.Mode != "allow" && plan.Mode != "block" {
		return errors.New("时段模式应为仅允许或禁止使用")
	}
	if len(plan.Windows) > 16 || len(plan.Rules) > 12 {
		return errors.New("每条配额最多设置 16 个时段和 12 条奖励规则")
	}
	if plan.Cap < 60 || plan.Cap > daySeconds || plan.Cap%60 != 0 {
		return errors.New("每日加时上限应为 1 到 1440 整分钟")
	}
	for i, w := range plan.Windows {
		if err := w.validate(); err != nil {
			return fmt.Errorf("时段 %d：%w", i+1, err)
		}
		if slices.ContainsFunc(plan.Windows[:i], w.overlaps) {
			return errors.New("同一天的使用时段不能重叠")
		}
	}
	seen := make(map[string]bool)
	for i, r := range plan.Rules {
		if !validKey.MatchString(r.ID) || seen[r.ID] || !validText(r.App, 128) {
			return errors.New("奖励规则编号重复、格式错误或缺少指定应用")
		}
		seen[r.ID] = true
		if err := r.Period.validate(); err != nil {
			return fmt.Errorf("奖励 %d：%w", i+1, err)
		}
		if r.Threshold < 1 || r.Threshold > int64(r.Period.End-r.Period.Start)*60 {
			return errors.New("达标用时应在奖励时段长度以内，至少 1 秒")
		}
		if err := validateAward(p, r.Seconds, r.Target, r.Title); err != nil {
			return fmt.Errorf("奖励 %d：%w", i+1, err)
		}
	}
	return nil
}

type calendar struct {
	date     string
	weekday  int
	minute   int
	midnight int64
}

func dayAt(now int64) calendar {
	t := time.Unix(now, 0).In(beijing)
	m := t.Hour()*60 + t.Minute()
	return calendar{date: t.Format(time.DateOnly), weekday: (int(t.Weekday())+6)%7 + 1, minute: m, midnight: now - int64(m*60+t.Second())}
}

func (w Period) applies(d calendar) bool {
	if w.Date != "" {
		return w.Date == d.date
	}
	return slices.Contains(w.Weekdays, d.weekday)
}

func (w Period) contains(minute int) bool { return w.Start <= minute && minute < w.End }

// Schedule returns whether access is restricted and the next boundary today.
// The end minute is exclusive. Never infer a full-day restriction for an
// unselected weekday, including dates after a one-off plan has expired.
func Schedule(p Policy, now int64) (bool, int64) {
	if !p.Enabled || p.Plan == nil || len(p.Plan.Windows) == 0 {
		return false, 0
	}
	d := dayAt(now)
	special := slices.ContainsFunc(p.Plan.Windows, func(w Period) bool { return w.Date == d.date })
	scheduled, inside, next := false, false, 1440
	for _, w := range p.Plan.Windows {
		if (w.Date != "") != special || !w.applies(d) {
			continue
		}
		scheduled = true
		if w.contains(d.minute) {
			inside = true
			next = min(next, w.End)
		}
		if w.Start > d.minute {
			next = min(next, w.Start)
		}
	}
	if !scheduled {
		return false, 0
	}
	return inside == (p.Plan.Mode == "block"), d.midnight + int64(next)*60
}
