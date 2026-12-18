package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"lansteward/internal/catalog"
	"lansteward/internal/ikuai"
)

const reviewedFile = ".state/reviewed.json"
const candidateFile = ".state/candidates.json"

type mapping struct {
	catalog.Entry
	Key      string    `json:"key"`
	Domain   string    `json:"domain"`
	Count    int       `json:"count"`
	Approved time.Time `json:"approved"`
}

type batch struct {
	Received int       `json:"received"`
	Generic  int       `json:"generic"`
	Covered  int       `json:"covered"`
	Excluded int       `json:"excluded"`
	Pending  []mapping `json:"pending"`
	Expires  time.Time `json:"expires"`
}

type reviews struct {
	batch
	Approved []mapping      `json:"approved"`
	Source   string         `json:"source"`
	Paused   map[string]int `json:"paused"`
}

func specificApplication(app catalog.Entry) bool {
	switch app.Category {
	case "网络协议", "未知应用", "未定义":
		return false
	}
	return !strings.Contains(app.Name, "通用协议") && !strings.HasSuffix(app.Name, "自定义")
}

func loadReviewed() ([]mapping, error) {
	data, err := os.ReadFile(reviewedFile)
	if errors.Is(err, os.ErrNotExist) {
		return []mapping{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []mapping
	if err := json.Unmarshal(data, &list); err != nil || list == nil {
		return nil, errors.New("invalid reviewed.json, check the local review archive")
	}
	for _, item := range list {
		if host, ok := ikuai.NormalizeHost(item.Domain); !ok || host != item.Domain || item.Approved.IsZero() || item.Count < 2 {
			return nil, errors.New("invalid saved domain approval")
		}
	}
	return list, nil
}

// A catalog refresh may add names, but cannot silently retarget an approval.
func withReviews(data snapshot, manual map[string]string, list []mapping) (*index, error) {
	data, err := withLocalApps(data)
	if err != nil {
		return nil, err
	}
	hosts := maps.Clone(manual)
	if hosts == nil {
		hosts = make(map[string]string)
	}
	for host, app := range data.localHosts {
		if _, exists := hosts[host]; exists {
			return nil, errors.New("local application conflicts with a configured host")
		}
		hosts[host] = app
	}
	keys := map[string]bool{}
	for _, item := range list {
		if item.Key == "" || keys[item.Key] || hosts[item.Domain] != "" {
			return nil, errors.New("duplicate approval or conflict with a configured host")
		}
		keys[item.Key] = true
		hosts[item.Domain] = item.Name
	}
	idx, err := compile(data, hosts)
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		app := idx.exact[item.Domain]
		if idx.localNames[app.Name] || !specificApplication(app) || app.Category != item.Category || app.Subcategory != item.Subcategory ||
			(item.ID != nil && app.ID != nil && *item.ID != *app.ID) {
			return nil, errors.New("catalog conflicts with a reviewed classification, check approvals before syncing")
		}
	}
	idx.reviewed = list
	return idx, nil
}

// Each refresh issues new opaque keys. The browser cannot invent a host or an application.
func (s *service) stage(items []ikuai.Candidate, now time.Time) {
	s.edits.Lock()
	defer s.edits.Unlock()
	s.stageLocked(items, now)
}

func (s *service) stageLocked(items []ikuai.Candidate, now time.Time) {
	q := batch{Received: len(items), Pending: []mapping{}, Expires: now.Add(15 * time.Minute)}
	counts := map[string]int{}
	for _, item := range items {
		counts[item.Domain]++
	}
	for _, item := range items {
		host, ok := ikuai.NormalizeHost(item.Domain)
		if s.demo && strings.HasSuffix(item.Domain, ".example.org") && validHost(item.Domain) {
			host, ok = item.Domain, true
		}
		if !ok || host != item.Domain || item.Count < 2 || counts[host] != 1 {
			q.Excluded++
			continue
		}
		app, found := s.index.names[item.Name]
		if !found || s.index.localNames[item.Name] {
			q.Excluded++
			continue
		}
		if !specificApplication(app) {
			q.Generic++
			continue
		}
		if s.index.match(host).Name != "" {
			q.Covered++
			continue
		}
		q.Pending = append(q.Pending, mapping{Entry: app, Key: rand.Text(), Domain: host, Count: item.Count})
	}
	s.queue = q
}

func (s *service) source() string {
	if s.demo {
		return "demo"
	}
	if os.Getenv("IKUAI_URL") != "" || os.Getenv("IKUAI_TOKEN_FILE") != "" || os.Getenv("IKUAI_TOKEN") != "" || os.Getenv("IKUAI_TLS_NAME") != "" {
		return "gateway"
	}
	return "file"
}

func (s *service) listReviews(now time.Time) reviews {
	s.edits.Lock()
	defer s.edits.Unlock()
	if !s.queue.Expires.After(now) {
		s.queue = batch{Pending: []mapping{}}
	}
	paused := map[string]int{}
	s.mu.Lock()
	for k, end := range s.paused {
		if end.After(now) {
			paused[k.Category]++
		}
	}
	s.mu.Unlock()
	return reviews{batch: s.queue, Source: s.source(), Approved: s.index.reviewed, Paused: paused}
}

var errStale = errors.New("候选已过期或记录已变动，请重新读取")
var errPaused = errors.New("有设备正在暂停该分类，请先恢复或等待暂停结束")

func (s *service) applyReview(action, key string, now time.Time) error {
	s.edits.Lock()
	defer s.edits.Unlock()
	idx := s.index
	approved := slices.Clone(idx.reviewed)
	pending := slices.Clone(s.queue.Pending)
	hasKey := func(m mapping) bool { return m.Key == key }
	switch action {
	case "approve":
		at := slices.IndexFunc(pending, hasKey)
		if at < 0 || !s.queue.Expires.After(now) {
			return errStale
		}
		m := pending[at]
		s.mu.Lock()
		for k, end := range s.paused {
			if k.Category == m.Category && end.After(now) {
				s.mu.Unlock()
				return errPaused
			}
		}
		s.mu.Unlock()
		m.Approved = now.UTC()
		m.Key = rand.Text()
		approved = append(approved, m)
		pending = slices.Delete(pending, at, at+1)
	case "revoke":
		at := slices.IndexFunc(approved, hasKey)
		if at < 0 {
			return errStale
		}
		approved = slices.Delete(approved, at, at+1)
	default:
		return errStale
	}
	next, err := withReviews(idx.data, s.cfg.Hosts, approved)
	if err != nil {
		return err
	}
	if err := s.validateBlocks(next); err != nil {
		return err
	}
	if !s.demo {
		if err := validateStoredBlocks(next); err != nil {
			return err
		}
		if err := writePrivate(reviewedFile, approved); err != nil {
			return fmt.Errorf("persist approvals: %w", err)
		}
	}
	s.mu.Lock()
	s.index = next
	s.queue.Pending = pending
	s.mu.Unlock()
	return nil
}

func (s *service) refreshReviews(r *http.Request) error {
	var items []ikuai.Candidate
	switch s.source() {
	case "demo":
		items = []ikuai.Candidate{
			{Name: "腾讯视频", Domain: "video.example.org", Count: 18},
			{Name: "知乎", Domain: "reader.example.org", Count: 9},
			{Name: "DeepSeek", Domain: "assistant.example.org", Count: 5},
		}
	case "gateway":
		cfg, err := sourceConfig()
		if err != nil {
			return err
		}
		records, err := ikuai.Candidates(r.Context(), cfg)
		if err != nil {
			return err
		}
		items = records
	case "file":
		f, err := os.Open(candidateFile)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		age := time.Since(info.ModTime())
		if age < 0 || age > 24*time.Hour || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return errors.New("expected a candidate snapshot less than one day old")
		}
		d := json.NewDecoder(f)
		d.DisallowUnknownFields()
		if d.Decode(&items) != nil || items == nil || len(items) > 500 || d.Decode(new(any)) != io.EOF {
			return errors.New("invalid local candidate snapshot")
		}
	}
	s.stage(items, time.Now())
	return nil
}
