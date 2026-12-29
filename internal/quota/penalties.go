package quota

import (
	"errors"
	"slices"
)

// Day is the effective Beijing date, independent of the time of issue.
type Penalty struct {
	ID      string `json:"id"`
	Day     string `json:"day"`
	At      int64  `json:"at"`
	Title   string `json:"title"`
	Seconds int64  `json:"seconds"`
	Revoked int64  `json:"revoked_at,omitempty"`
}

// Require the issue day as well so a stale "tomorrow" never becomes "today".
type Deduction struct {
	Key          string `json:"request_id"`
	Day          string `json:"day"`
	EffectiveDay string `json:"effective_day"`
	Title        string `json:"title"`
	Seconds      int64  `json:"seconds"`
}

func (s State) PenaltySeconds(day string) int64 {
	var seconds int64
	if s.Rewards != nil {
		for _, v := range s.Rewards.Penalties {
			if v.Day == day && v.Revoked == 0 {
				seconds += v.Seconds
			}
		}
	}
	return seconds
}

func Tomorrow(now int64) string {
	return date(now + daySeconds)
}

// Deduct changes the effective daily limit only. Used can exceed that limit.
func Deduct(p Policy, s State, now int64, d Deduction) (State, error) {
	today := dayAt(now)
	switch {
	case !p.Enabled || p.DailySeconds <= 0:
		return s, errors.New("请先启用配额并设置每日总额")
	case d.Day != today.date || d.EffectiveDay != d.Day && d.EffectiveDay != Tomorrow(now) || s.Rewards != nil && now < s.Rewards.LastEvent:
		return s, errors.New("仅能扣减今天或明天的总额，请刷新后核对日期")
	case !validKey.MatchString(d.Key) || !validText(d.Title, 40):
		return s, errors.New("请提供唯一请求编号并填写 1 到 40 个字的扣时原因")
	case d.Seconds < 60 || d.Seconds%60 != 0 || d.Seconds > daySeconds:
		return s, errors.New("扣时须为 1 到 1440 整分钟")
	}
	next := Tick(p, s, now)
	book := next.ledgerCopy()
	id, count := "penalty-"+d.Key, 0
	for _, v := range book.Penalties {
		if v.ID == id {
			return s, errors.New("这笔扣时已处理，请刷新核对记录")
		}
		if v.At >= today.midnight {
			count++
		}
	}
	// Bound by issue day. Three days of history always retain tomorrow's
	// scheduled entries and every still-reversible deduction.
	if count >= maxGrantsPerDay {
		return s, errors.New("本配额今日已达到 32 笔扣时记录上限")
	}
	total := p.DailySeconds
	if d.EffectiveDay == d.Day {
		total = grossLimits(p, next).Daily
	}
	if d.Seconds+next.PenaltySeconds(d.EffectiveDay) > total {
		return s, errors.New("扣减分钟数超过该日可用总额，请减少分钟数")
	}
	if len(book.Penalties) >= maxHistory {
		book.Penalties = slices.Clone(book.Penalties[len(book.Penalties)-maxHistory+1:])
	}
	book.Penalties = append(book.Penalties, Penalty{ID: id, Day: d.EffectiveDay, At: now, Title: d.Title, Seconds: d.Seconds})
	book.LastEvent = now
	next.Rewards = &book
	return Tick(p, next, now), nil
}

func RevokePenalty(p Policy, s State, now int64, day, id string) (State, error) {
	next := Tick(p, s, now)
	if next.Rewards != nil && day == next.Day && now >= next.Rewards.LastEvent {
		for i, v := range next.Rewards.Penalties {
			if id == v.ID && v.Revoked == 0 && (v.Day == day || v.Day == Tomorrow(now)) {
				book := next.ledgerCopy()
				book.Penalties[i].Revoked = now
				book.LastEvent = now
				next.Rewards = &book
				return Tick(p, next, now), nil
			}
		}
	}
	return s, errors.New("扣时已撤销、已过期或日期已变化，请刷新核对")
}
