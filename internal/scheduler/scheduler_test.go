package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManualTriggerAndShutdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "updates.json")
	started := make(chan string, 1)
	run := func(ctx context.Context, id string) (string, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 4*time.Minute {
			t.Error("expected per-job deadline")
		}
		started <- id
		<-ctx.Done()
		return "", ctx.Err()
	}
	s, err := Open(path, run)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Jobs(); len(got) != 3 || !got[0].Enabled || got[0].Time != "04:15" ||
		got[1].Enabled || got[1].Time != "02:45" || got[2].Enabled || got[2].Time != "03:15" {
		t.Fatalf("unexpected initial jobs: %+v", got)
	}
	if s.Configure("other", true, "04:15") == nil || s.Configure("publish", true, "4:15") == nil ||
		s.Configure("collect", true, "24:00") == nil || s.Trigger("unknown") == nil {
		t.Fatal("accepted an invalid job ID or time")
	}
	if err := s.Configure("subscribe", false, "06:05"); err != nil {
		t.Fatal(err)
	}
	if err := s.Trigger("publish"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	select {
	case id := <-started:
		if id != "publish" || !s.Jobs()[2].Running || s.Trigger("publish") == nil || s.Trigger("collect") == nil {
			t.Fatal("manual run not exclusive")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("manual job did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil || s.Trigger("publish") == nil {
			t.Fatal("scheduler did not stop cleanly")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shutdown leaked a running job")
	}
	restored, err := Open(path, run)
	if err != nil {
		t.Fatal(err)
	}
	jobs := restored.Jobs()
	if jobs[0].NextAt != "" || jobs[0].Time != "06:05" || jobs[2].Running || jobs[2].Status != "failed" || jobs[2].NextAt != "" {
		t.Fatalf("unexpected restored state: %+v", jobs)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("missing or unsafe state file: %v", err)
	}
}

func TestDailyReservationAndRetryAcrossRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "updates.json")
	open := func() *Scheduler {
		t.Helper()
		s, err := Open(path, func(context.Context, string) (string, error) { return "ok", nil })
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	due, err := time.ParseInLocation(time.RFC3339, s.Jobs()[0].NextAt, beijing)
	if err != nil || due.Format("15:04Z07:00") != "04:15+08:00" {
		t.Fatal("invalid Beijing schedule")
	}
	reserve := func(at time.Time, want string) attempt {
		t.Helper()
		a, err := s.reserve(at)
		if err != nil || a.id != want {
			t.Fatalf("reserve at %v: %+v, %v", at, a, err)
		}
		return a
	}
	reserve(due.Add(-time.Second), "")
	for _, at := range []time.Time{due, due.Add(15 * time.Minute)} {
		if err := s.complete(reserve(at, "subscribe"), at, "", errors.New("temporary failure")); err != nil {
			t.Fatal(err)
		}
		s = open()
		reserve(at.Add(14*time.Minute), "")
	}
	reserve(due.Add(3*time.Hour), "")
	tomorrow := due.AddDate(0, 0, 1)
	reserve(tomorrow, "subscribe")
	s = open()
	reserve(tomorrow.Add(time.Minute), "")
	if job := s.Jobs()[0]; job.Status != "failed" || job.Running || job.NextAt != tomorrow.AddDate(0, 0, 1).Format(time.RFC3339) {
		t.Fatalf("interrupted reservation replayed: %+v", job)
	}
}
