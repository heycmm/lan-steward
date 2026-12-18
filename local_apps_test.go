package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"lansteward/internal/catalog"
	"lansteward/internal/ikuai"
)

const fixtureLocalApps = `[{"name":"Offline video","category":"Media","subcategory":"Player","hosts":["media.example.test"]}]`

func TestStandaloneLocalApps(t *testing.T) {
	t.Chdir(t.TempDir())
	const file = "local-apps.json"
	t.Setenv("STEWARD_LOCAL_APPS_FILE", file)
	if err := os.WriteFile(file, []byte(fixtureLocalApps), 0644); err != nil {
		t.Fatal(err)
	}
	idx, err := readIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	const name = "Offline video"
	verify := func(idx *index) {
		t.Helper()
		app := idx.match("media.example.test")
		if app.Name != name || app.ID != nil || app.Category != "Media" || idx.match("other.media.example.test").Name != "" || !idx.localNames[name] {
			t.Fatal("local application not restricted to its exact name and hosts")
		}
		if err := trusted(idx.data.Document, nil); err != nil {
			t.Fatal(err)
		}
	}
	verify(idx)
	s := &service{index: idx}
	now := time.Now()
	d := seed()
	d.Updated = now
	if err := s.installUpdate(&d); err != nil {
		t.Fatal(err)
	}
	verify(s.index)
	reopened, err := readIndex(nil)
	if err != nil {
		t.Fatal(err)
	}
	verify(reopened)
	body, err := os.ReadFile(subscriptionFile)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte(name)) || bytes.Contains(body, []byte("media.example.test")) {
		t.Fatal("subscription contains a local definition")
	}
	s.stage([]ikuai.Candidate{{Name: name, Domain: "cdn.example.org", Count: 8}}, now)
	if len(s.queue.Pending) != 0 {
		t.Fatal("private local definition used as an iKuai candidate")
	}
	raw := ikuai.ClientSnapshot{Apps: []ikuai.ClientApp{{ID: 900, Name: name, Level1: "Original"}}}
	if s.nativeLabels(raw).Apps[0].Level1 != "Original" {
		t.Fatal("local app changed native classification")
	}
	prev := s.index
	newID := int64(900)
	conflict := collection{local: privateCatalog{Entries: []catalog.Entry{{Name: name, Category: "Media", Subcategory: "Player", ID: &newID}}}}
	if err := s.reloadPrivate(mergeLocal(d, conflict.local), conflict); err == nil || s.index != prev {
		t.Fatal("same-name private sync replaced active policy")
	}
	if _, err := os.Stat(catalogFile); !os.IsNotExist(err) {
		t.Fatal("rejected refresh wrote local labels")
	}
}

func TestRejectConflictingLocalApps(t *testing.T) {
	t.Chdir(t.TempDir())
	const file = "apps.json"
	t.Setenv("STEWARD_LOCAL_APPS_FILE", file)
	for _, raw := range []string{
		"[]", "null", fixtureLocalApps + "{}",
		strings.Replace(fixtureLocalApps, `"name"`, `"id":37,"name"`, 1),
		strings.Replace(fixtureLocalApps, `"name"`, `"name":"duplicate","name"`, 1),
		strings.Replace(fixtureLocalApps, `"name"`, `"Name"`, 1),
		strings.Replace(fixtureLocalApps, "Offline video", "NetFlix", 1),
		strings.Replace(fixtureLocalApps, "media.example.test", "www.bilibili.com", 1),
		strings.Replace(fixtureLocalApps, "media.example.test", "*.example.test", 1),
		strings.Replace(fixtureLocalApps, "media.example.test", "co.uk", 1),
		strings.Replace(fixtureLocalApps, "media.example.test", `media.example.test","media.example.test`, 1),
	} {
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readIndex(nil); err == nil {
			t.Fatal("malformed definition or rule collision accepted")
		}
	}
	if err := os.WriteFile(file, []byte(fixtureLocalApps), 0600); err != nil {
		t.Fatal(err)
	}
	for _, conflicting := range []string{"media.example.test", "~media.example.test"} {
		if _, err := readIndex(map[string]string{conflicting: "NetFlix"}); err == nil {
			t.Fatal("configured host collision accepted")
		}
	}
	if err := os.Symlink(file, "alias"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_LOCAL_APPS_FILE", "alias")
	if _, err := readIndex(nil); err == nil {
		t.Fatal("symbolic link accepted")
	}
	t.Setenv("STEWARD_LOCAL_APPS_FILE", file)
	if err := os.Chmod(file, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := readIndex(nil); err == nil {
		t.Fatal("writable shared configuration accepted")
	}
}
