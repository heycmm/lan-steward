// Package scheduler runs a single container's daily jobs on Beijing time.
package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

type Job struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	Time    string `json:"time"`
	Running bool   `json:"running"`
	LastAt  string `json:"lastAt"`
	Status  string `json:"status"`
	Message string `json:"message"`
	NextAt  string `json:"nextAt"`
}

// Run must respect cancellation. Both return values must be safe to display.
type Run func(ctx context.Context, id string) (string, error)

type record struct {
	Job
	Day string `json:"day,omitempty"` // Last automatic start, including an unfinished one.
}

type Scheduler struct {
	mu      sync.Mutex
	path    string
	run     Run
	records []record
	pending string
	wake    chan struct{}
	started bool
	closed  bool
}

func defaults() []record {
	return []record{
		{Job: Job{ID: "subscribe", Enabled: true, Time: "04:15", Status: "idle"}},
		{Job: Job{ID: "collect", Time: "02:45", Status: "idle"}},
		{Job: Job{ID: "publish", Time: "03:15", Status: "idle"}},
	}
}

// DefaultJobs describes the read-only menu when no scheduler is running.
func DefaultJobs() []Job {
	records := defaults()
	jobs := make([]Job, len(records))
	for i, r := range records {
		jobs[i] = r.Job
		jobs[i].Enabled = false
	}
	return jobs
}

func validTime(value string) bool {
	t, err := time.Parse("15:04", value)
	return err == nil && t.Format("15:04") == value
}

func (r record) today(now time.Time) time.Time {
	t, _ := time.Parse("15:04", r.Time) // Validated on load and configuration.
	return time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, beijing)
}

func (r record) next(now time.Time) string {
	if !r.Enabled {
		return ""
	}
	at := r.today(now)
	if !at.After(now) || r.Day == now.Format(time.DateOnly) {
		at = at.AddDate(0, 0, 1)
	}
	return at.Format(time.RFC3339)
}

// Discard missed days after a restart or suspend. Only today's run can catch up.
func (r record) dueAt(now time.Time) string {
	if r.Enabled && r.NextAt < now.Format(time.DateOnly) {
		return r.today(now).Format(time.RFC3339)
	}
	return r.NextAt
}

// Open owns one state file per running instance. A saved in-flight operation
// may already have had side effects, so a restart never replays it blindly.
func Open(path string, run Run) (*Scheduler, error) {
	if path == "" || run == nil {
		return nil, errors.New("scheduler requires a state path and a runner")
	}
	s := &Scheduler{path: path, run: run, wake: make(chan struct{}, 1)}
	now := time.Now().In(beijing)
	records := defaults()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		for i, r := range records {
			records[i].NextAt = r.next(now)
		}
	case err != nil:
		return nil, err
	default:
		var saved []record
		d := json.NewDecoder(bytes.NewReader(data))
		d.DisallowUnknownFields()
		if d.Decode(&saved) != nil || d.Decode(new(any)) != io.EOF || len(saved) != len(records) {
			return nil, errors.New("invalid scheduler state, expected three jobs")
		}
		for i, r := range saved {
			if r.ID != records[i].ID || !validTime(r.Time) || r.Enabled != (r.NextAt != "") ||
				r.Running != (r.Status == "running") || !slices.Contains([]string{"idle", "running", "success", "failed"}, r.Status) {
				return nil, fmt.Errorf("invalid scheduler state for %s", records[i].ID)
			}
			for _, value := range []string{r.LastAt, r.NextAt} {
				if parsed, err := time.Parse(time.RFC3339, value); value != "" && (err != nil || parsed.In(beijing).Format(time.RFC3339) != value) {
					return nil, fmt.Errorf("invalid timestamp for %s", r.ID)
				}
			}
			if _, err := time.Parse(time.DateOnly, r.Day); r.Day != "" && err != nil {
				return nil, fmt.Errorf("invalid schedule date for %s", r.ID)
			}
			if r.Running {
				r.Running, r.Status, r.Message = false, "failed", "上次执行中断，请核对结果后再手动运行"
			}
			r.NextAt = r.dueAt(now)
			records[i] = r
		}
	}
	if err := s.save(records); err != nil {
		return nil, err
	}
	return s, nil
}

// Store the reservation before Run and the final result afterwards.
func (s *Scheduler) save(records []record) error {
	f, err := os.CreateTemp(filepath.Dir(s.path), ".schedule-")
	if err != nil {
		return err
	}
	err = errors.Join(json.NewEncoder(f).Encode(records), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), s.path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	s.records = records
	return nil
}

func (s *Scheduler) Jobs() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := make([]Job, len(s.records))
	now := time.Now().In(beijing)
	for i, r := range s.records {
		jobs[i] = r.Job
		jobs[i].NextAt = r.dueAt(now)
		if r.ID == s.pending {
			jobs[i].Running, jobs[i].Status, jobs[i].Message = true, "running", "等待执行"
		}
	}
	return jobs
}

func (s *Scheduler) Configure(id string, enabled bool, hhmm string) error {
	if !validTime(hhmm) {
		return errors.New("请输入 24 小时制时间 HH:MM")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("调度器已停止")
	}
	for i, r := range s.records {
		if r.ID != id {
			continue
		}
		if r.Enabled == enabled && r.Time == hhmm {
			return nil
		}
		r.Enabled, r.Time = enabled, hhmm
		r.NextAt = r.next(time.Now().In(beijing))
		next := slices.Clone(s.records)
		next[i] = r
		return s.save(next)
	}
	return errors.New("未知定时任务")
}

// Trigger queues work without waiting for external calls, even for disabled jobs.
// A request can be queued before Serve starts, including during first-run setup.
func (s *Scheduler) Trigger(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("调度器已停止")
	}
	if !slices.ContainsFunc(s.records, func(r record) bool { return r.ID == id }) {
		return errors.New("未知定时任务")
	}
	if s.pending != "" || slices.ContainsFunc(s.records, func(r record) bool { return r.Running }) {
		return errors.New("已有任务正在执行，请稍后再试")
	}
	s.pending = id
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

type attempt struct {
	id    string
	retry bool
}

func (s *Scheduler) reserve(now time.Time) (attempt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stamp := now.Format(time.RFC3339)
	slot, earliest := -1, ""
	for i, r := range s.records {
		if r.ID == s.pending {
			slot = i
			break
		}
		if at := r.dueAt(now); at != "" && at <= stamp && (slot < 0 || at < earliest) {
			slot, earliest = i, at
		}
	}
	if slot < 0 {
		return attempt{}, nil
	}
	next := slices.Clone(s.records)
	r := &next[slot]
	day := now.Format(time.DateOnly)
	due := r.Enabled && r.dueAt(now) <= stamp
	a := attempt{id: r.ID, retry: due && r.Day != day}
	if due {
		r.Day = day
		r.NextAt = r.next(now)
	}
	r.Running, r.Status, r.Message, r.LastAt = true, "running", "正在执行", stamp
	if err := s.save(next); err != nil {
		return attempt{}, err
	}
	s.pending = ""
	return a, nil
}

func (s *Scheduler) complete(a attempt, now time.Time, message string, result error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := slices.Clone(s.records)
	i := slices.IndexFunc(next, func(r record) bool { return r.ID == a.id })
	r := &next[i]
	r.Running, r.Status = false, "success"
	if result != nil {
		r.Status, message = "failed", result.Error()
		retry := now.Add(15 * time.Minute)
		if a.retry && r.Enabled && retry.Format(time.DateOnly) == r.Day && !errors.Is(result, context.Canceled) {
			r.NextAt = retry.Format(time.RFC3339)
		}
	} else if r.Day == now.Format(time.DateOnly) {
		// A successful manual retry supersedes a pending automatic retry.
		r.NextAt = r.next(now)
	}
	text := []rune(message)
	r.Message = string(text[:min(len(text), 512)])
	return s.save(next)
}

// Serve serializes scheduled and manual work. The runner deadline is four minutes.
func (s *Scheduler) Serve(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return errors.New("scheduler is already started")
	}
	s.started = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.closed, s.pending = true, ""
		s.mu.Unlock()
	}()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		a, err := s.reserve(time.Now().In(beijing))
		if err != nil {
			return err
		}
		if a.id == "" {
			select {
			case <-ctx.Done():
			case <-ticker.C:
			case <-s.wake:
			}
			continue
		}
		task, cancel := context.WithTimeout(ctx, 4*time.Minute)
		message, err := s.run(task, a.id)
		if task.Err() != nil {
			err = task.Err()
		}
		cancel()
		if err := s.complete(a, time.Now().In(beijing), message, err); err != nil {
			return err
		}
	}
	return nil
}
