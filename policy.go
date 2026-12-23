package main

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"lansteward/internal/advisor"
	"lansteward/internal/scheduler"
)

type scope struct{ Client, Category string }
type counter struct{ Queries, Refused int64 }

type service struct {
	router    *nativeSource
	native    []*nativeTimer
	usage     *usageState
	quotaDeny map[appKey]bool
	panel     consoleBinding
	tasks     *scheduler.Scheduler
	// Writers acquire edits before mu. DNS lookups only use mu and never wait on disk.
	edits        sync.Mutex
	loading      sync.Mutex
	preview      bool
	queue        batch
	cfg          settings
	model        advisor.Config
	demo         bool
	mu           sync.Mutex
	domainMu     sync.Mutex
	domainBlocks []domainBlock
	index        *index
	day          string
	metrics      map[scope]counter
	paused       map[scope]time.Time
	blocks       blockSet
	warning      string
}

func (s *service) rotate(now time.Time) {
	day := now.Format(time.DateOnly)
	if day != s.day {
		s.metrics = make(map[scope]counter)
		s.day = day
	}
}

func (s *service) decide(client, domain string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.rotate(now)
	app := s.index.match(domain)
	key := scope{client, app.Category}
	denied := s.deniedLocked(client, app, now)
	c := s.metrics[key]
	c.Queries++
	if denied {
		c.Refused++
	}
	s.metrics[key] = c
	return denied
}

type row struct {
	High     bool     `json:"high"`
	Category string   `json:"category"`
	Queries  int64    `json:"queries"`
	Refused  int64    `json:"refused"`
	Until    int64    `json:"until"`
	Apps     []string `json:"apps"`
}

func (s *service) summary(client string, now time.Time) []row {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rotate(now)
	groups := s.index.groups
	rows := make([]row, 0, len(groups))
	for category, apps := range groups {
		key := scope{client, category}
		c := s.metrics[key]
		r := row{Category: category, Apps: apps, Queries: c.Queries, Refused: c.Refused}
		if until := s.paused[key]; until.After(now) {
			r.Until = until.Unix()
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Queries == rows[j].Queries {
			return rows[i].Category < rows[j].Category
		}
		return rows[i].Queries > rows[j].Queries
	})
	threshold := advisor.HighBand(facts(rows, s.cfg.Budget))
	for i, r := range rows {
		rows[i].High = threshold > 0 && r.Category != "" && r.Queries >= threshold
	}
	return rows
}

func (s *service) change(k scope, action, version string, now time.Time) error {
	if !slices.Contains(s.cfg.Clients, k.Client) || k.Category == "" {
		return errors.New("请选择已接入的设备和可执行的分类")
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.index.groups[k.Category]) == 0 {
		return errors.New("该分类没有可执行的域名规则")
	}
	switch action {
	case "pause":
		if s.index.version != version {
			return errors.New("域名规则已更新，请重新审阅暂停范围")
		}
		if s.paused[k].After(now) {
			return errors.New("该分类已暂停，请刷新页面")
		}
		s.paused[k] = now.Add(30 * time.Minute)
	case "resume":
		delete(s.paused, k)
	default:
		return errors.New("不支持的动作")
	}
	s.signalRefresh()
	return nil
}

// Wake the quota loop after a DNS-policy change so IP/connection restrictions
// are pushed immediately instead of waiting for the next timer tick.
func (s *service) signalRefresh() {
	q := s.usage
	if q == nil || q.refresh == nil {
		return
	}
	select {
	case q.refresh <- struct{}{}:
	default:
	}
}

func facts(rows []row, budget int64) []advisor.Fact {
	var out []advisor.Fact
	for _, r := range rows {
		if r.Category != "" && r.Queries > 0 {
			out = append(out, advisor.Fact{ID: fmt.Sprintf("c%d", len(out)+1), Category: r.Category, Queries: r.Queries, Budget: budget})
		}
		if len(out) == 12 {
			break
		}
	}
	return out
}

func (s *service) sample() {
	s.rotate(time.Now())
	for i, client := range s.cfg.Clients {
		for category, n := range map[string]int64{"休闲娱乐": 238, "网络游戏": 116, "社交通讯": 87, "办公协作": 22, "效率工具": 39, "生活服务": 12, "传输下载": 7, "": 45} {
			count := n / int64(i+1)
			if i == 1 && category == "办公协作" {
				count = 218
			}
			s.metrics[scope{client, category}] = counter{Queries: count}
		}
	}
}
