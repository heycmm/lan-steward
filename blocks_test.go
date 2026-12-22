package main

import (
	"os"
	"slices"
	"testing"
	"time"

	"lansteward/internal/catalog"
	"lansteward/internal/gateway"
)

func TestApplicationBlockLifecycle(t *testing.T) {
	t.Chdir(t.TempDir())
	const first, second = "192.0.2.42", "192.0.2.43"
	const app, host = "示例课程", "video.example.org"
	cfg := settings{Config: gateway.Config{Clients: []string{first, second}}}
	build := func(category string, hosts map[string]string) *index {
		t.Helper()
		data := seed()
		data.Entries = append(data.Entries, catalog.Entry{Name: app, Category: category})
		idx, err := withReviews(data, hosts, nil)
		if err != nil {
			t.Fatal(err)
		}
		return idx
	}
	idx := build("学习教育", map[string]string{host: app})
	s := &service{cfg: cfg, index: idx}
	if _, err := s.editBlocks(blockChange{Client: first, Version: "stale", Block: []string{app}}); err == nil {
		t.Fatal("accepted a stale request")
	}
	if _, err := s.editBlocks(blockChange{Client: "192.0.2.1", Version: idx.version, Block: []string{app}}); err == nil {
		t.Fatal("accepted an unmanaged client")
	}
	if _, err := s.editBlocks(blockChange{Client: first, Version: idx.version, Block: []string{app}}); err != nil {
		t.Fatal(err)
	}
	if !s.decide(first, host) || s.decide(second, host) || s.decide(first, "sub."+host) {
		t.Fatal("an application block must be scoped to its device and mapped domains")
	}
	info, err := os.Stat(blocksFile)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("missing or insecure block storage: %v", err)
	}
	conflict := build("办公协作", map[string]string{host: app})
	missing := build("学习教育", nil)
	next := build("学习教育", map[string]string{host: app, "new.example.org": app})
	s.edits.Lock()
	valid := s.validateBlocks(conflict) != nil && s.validateBlocks(missing) != nil && s.validateBlocks(next) == nil
	s.edits.Unlock()
	if !valid || !s.decide(first, host) {
		t.Fatal("invalid update accepted, valid update rejected or existing block lost")
	}
	restored := &service{cfg: cfg, index: next, paused: make(map[scope]time.Time)}
	if err := restored.restoreBlocks(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(restored.blockedApps(first), []string{app}) || !restored.decide(first, "new.example.org") {
		t.Fatal("restored application block did not cover the new mapping")
	}
	if err := restored.change(scope{first, "学习教育"}, "pause", next.version, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.editBlocks(blockChange{Client: first, Version: "stale", Unblock: []string{app}}); err == nil {
		t.Fatal("accepted a stale unblock")
	}
	if _, err := restored.editBlocks(blockChange{Client: first, Version: next.version, Unblock: []string{app}}); err != nil {
		t.Fatal(err)
	}
	if !restored.decide(first, host) {
		t.Fatal("unblocking an app cancelled the independent category pause")
	}
	restarted := &service{cfg: cfg, index: next}
	if err := restarted.restoreBlocks(); err != nil || restarted.decide(first, host) {
		t.Fatalf("unblock did not survive restart: %v", err)
	}
}

func TestApplicationBlocksRequireDurableStorageOnlyInServe(t *testing.T) {
	t.Chdir(t.TempDir())
	const client = "192.0.2.42"
	idx, err := withReviews(seed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(blocksFile, 0700); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*service{{demo: true}, {preview: true}, {}} {
		s.cfg.Clients, s.index = []string{client}, idx
		inMemory := s.demo || s.preview
		if _, err := s.editBlocks(blockChange{Client: client, Version: idx.version, Block: []string{"腾讯视频"}}); (err == nil) != inMemory || s.decide(client, "v.qq.com") != inMemory {
			t.Fatal("failed save changed live DNS policy or simulation tried to persist")
		}
	}
}
