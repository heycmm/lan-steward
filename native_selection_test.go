package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/ikuai"
	"lansteward/internal/quota"
	"lansteward/internal/usage"
)

func TestNativeSelectionRestart(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, key := range []string{"STEWARD_METER_PIPE", "STEWARD_LOCAL_SESSION", "STEWARD_CONNECTION_ONLY", "STEWARD_OBSERVE_ONLY", "IKUAI_TOKEN_FILE", "IKUAI_TLS_NAME"} {
		t.Setenv(key, "")
	}
	t.Setenv("STEWARD_METER", "off")
	t.Setenv("IKUAI_TOKEN", "test-only")
	t.Setenv("IKUAI_URL", "https://router.invalid")

	first := nativeBinding{
		ID: "first", Client: "192.0.2.41",
		Rule:   ikuai.NativeRule{ID: 7, MAC: "02:00:00:00:00:41", Fingerprint: strings.Repeat("a", 64)},
		Groups: []ikuai.Group{{Name: "Original", Members: []string{"OriginalApp"}}},
	}
	peer := nativeBinding{
		ID: "peer", Client: "192.0.2.42",
		Rule: ikuai.NativeRule{ID: 8, MAC: "02:00:00:00:00:42", Fingerprint: strings.Repeat("b", 64)},
	}
	const path = "timers.json"
	enrollment, err := json.Marshal([]nativeBinding{peer, first})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, enrollment, 0400); err != nil {
		t.Fatal(err)
	}
	p := quota.Policy{ID: first.ID, Clients: []string{first.Client}, Apps: []string{"Video"},
		Enabled: true, Clock: quota.ClockTraffic, DailySeconds: 10800, SessionSeconds: 1800, RestSeconds: 1800}
	disabled := p
	disabled.ID, disabled.Clients, disabled.Enabled = peer.ID, []string{peer.Client}, false
	items := []allowance{
		{Policy: p, MAC: first.Rule.MAC, State: quota.State{Used: 3750, SessionUsed: 1800, RestUntil: time.Now().Unix() + 900}},
		{Policy: disabled, MAC: peer.Rule.MAC, State: quota.State{Used: 51, SessionUsed: 17}},
	}
	if err := writePrivate(quotaFile, checkpoint{Items: items}); err != nil {
		t.Fatal(err)
	}

	checkBalances := func(s *service) {
		t.Helper()
		if len(s.usage.items) != len(items) {
			t.Fatalf("lost quotas: %d", len(s.usage.items))
		}
		for i, want := range items {
			got := s.usage.items[i]
			want.State = quota.Restart(want.Policy, want.State, time.Now().Unix())
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("edit changed quota %s: got %+v, want %+v", want.Policy.ID, got, want)
			}
		}
	}
	restart := func() *service {
		t.Helper()
		s := &service{cfg: settings{Config: gateway.Config{Address: "192.0.2.9/24", LANAccess: true}}}
		if err := s.bindNative(path); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.router.reader.Close)
		if err := s.initQuotas(); err != nil {
			t.Fatal(err)
		}
		checkBalances(s)
		return s
	}

	s := restart()
	n, other := s.timerFor(first.ID), s.timerFor(peer.ID)
	peerStatus := ikuai.RuleStatus{Fingerprint: strings.Repeat("c", 64), Apps: []string{"PeerApp"}, Groups: []string{"Peer"}}
	peerGroups := []ikuai.Group{{Name: "Peer", Members: []string{"Music"}}}
	if err := s.publishSelection(other, ikuai.RuleStatus{}, nil); err == nil {
		t.Fatal("accepted an empty readback")
	}
	if err := s.publishSelection(other, peerStatus, peerGroups); err != nil {
		t.Fatal(err)
	}
	checkBalances(s)
	edit := ikuai.RuleEdit{
		Rule: n.Rule, Guard: strings.Repeat("d", 64), Enabled: true,
		Apps: []string{"Video"}, PriorGroups: n.Groups,
		Groups: []ikuai.ProtocolGroup{{ID: 4, Name: "Live", Members: []string{"Broadcast"}}},
	}
	n.priorLabels = []string{"Original category"}
	if err := n.saveSelection(n.Rule.Fingerprint, n.Groups, &edit); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(n.selectionPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("selection file permissions: %v", info.Mode())
	}

	// Simulate interruption after journaling but before router confirmation.
	s = restart()
	n = s.timerFor(first.ID)
	if !reflect.DeepEqual(n.pendingEdit, &edit) || !reflect.DeepEqual(n.nativeBinding, first) || n.view.Confirmed {
		t.Fatal("restart lost the exact pending edit or activated it before confirmation")
	}
	n.meter.previous.Online = true
	s.usage.activity[first.ID] = activity{LastAt: 10}
	s.usage.activity[peer.ID] = activity{LastAt: 20}
	confirmed := ikuai.RuleStatus{Fingerprint: strings.Repeat("e", 64), Enabled: true, Apps: edit.Apps, Groups: []string{"Live"}}
	if err := s.publishSelection(n, confirmed, edit.Bindings()); err != nil {
		t.Fatal(err)
	}
	checkBalances(s)
	if n.pendingEdit != nil || !n.view.Confirmed || !n.view.Enabled || !reflect.DeepEqual(n.view.Protocols, confirmed.Apps) ||
		!reflect.DeepEqual(n.view.Groups, confirmed.Groups) || !reflect.DeepEqual(n.scope, usage.NewScope([]string{"Video", "Broadcast"})) {
		t.Fatal("confirmed edit did not replace the pending scope and visible application list")
	}
	if _, stale := s.usage.activity[first.ID]; stale || n.meter.previous.Online || s.usage.activity[peer.ID].LastAt != 20 {
		t.Fatal("edit must invalidate only the affected device's traffic baseline")
	}

	s = restart()
	for _, want := range []nativeBinding{first, peer} {
		timer := s.timerFor(want.ID)
		anchor := want.Rule.Fingerprint
		if want.ID == first.ID {
			if !reflect.DeepEqual(timer.priorLabels, []string{"Original category"}) || len(s.timerFor(peer.ID).priorLabels) != 0 {
				t.Fatal("previously confirmed category did not remain selectable on just its original device")
			}
			want.Rule.Fingerprint, want.Groups = confirmed.Fingerprint, edit.Bindings()
		} else {
			want.Rule.Fingerprint, want.Groups = peerStatus.Fingerprint, peerGroups
		}
		if timer.anchor != anchor || timer.pendingEdit != nil || !reflect.DeepEqual(timer.nativeBinding, want) {
			t.Fatalf("wrong selection restored for %s: %+v", want.ID, timer.nativeBinding)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, enrollment) {
		t.Fatal("editing rules rewrote the read-only enrollment")
	}
}

func TestNativeSelectionRejectsDrift(t *testing.T) {
	t.Chdir(t.TempDir())
	enrolled := nativeBinding{ID: "first", Client: "192.0.2.41", Rule: ikuai.NativeRule{
		ID: 7, MAC: "02:00:00:00:00:41", Fingerprint: strings.Repeat("a", 64),
	}}
	valid := savedSelection{Anchor: enrolled.Rule.Fingerprint, Policy: enrolled.ID, Client: enrolled.Client, Rule: enrolled.Rule,
		Groups: []ikuai.Group{{Name: "Live", Members: []string{"Broadcast"}}}}
	valid.Rule.Fingerprint = strings.Repeat("b", 64)
	wrongMAC, wrongID, wrongAnchor, wrongPolicy, wrongClient, wrongPending, badPin := valid, valid, valid, valid, valid, valid, valid
	wrongMAC.Rule.MAC = "02:00:00:00:00:42"
	wrongID.Rule.ID = 8
	wrongAnchor.Anchor = strings.Repeat("c", 64)
	wrongPolicy.Policy = "peer"
	wrongClient.Client = "192.0.2.42"
	wrongPending.Pending = &ikuai.RuleEdit{Rule: enrolled.Rule}
	badPin.Rule.Fingerprint = ""
	for name, record := range map[string]savedSelection{
		"MAC": wrongMAC, "rule": wrongID, "anchor": wrongAnchor, "policy": wrongPolicy,
		"client": wrongClient, "stale pending fingerprint": wrongPending, "empty fingerprint": badPin,
	} {
		t.Run(name, func(t *testing.T) {
			n := &nativeTimer{nativeBinding: enrolled, anchor: enrolled.Rule.Fingerprint}
			if err := writePrivate(n.selectionPath(), record); err != nil {
				t.Fatal(err)
			}
			if err := n.loadRuleSelection(); err == nil {
				t.Fatal("accepted a mismatched selection")
			}
			if !reflect.DeepEqual(n.nativeBinding, enrolled) || n.pendingEdit != nil {
				t.Fatal("rejected selection partially overwrote the enrollment")
			}
		})
	}
}

func TestNativeSelectionFailedCheckpointKeepsPending(t *testing.T) {
	t.Chdir(t.TempDir())
	rule := ikuai.NativeRule{ID: 7, MAC: "02:00:00:00:00:41", Fingerprint: strings.Repeat("a", 64)}
	edit := &ikuai.RuleEdit{Rule: rule, Guard: strings.Repeat("b", 64), Apps: []string{"Video"}}
	n := &nativeTimer{nativeBinding: nativeBinding{ID: "first", Client: "192.0.2.41", Rule: rule}, anchor: rule.Fingerprint, pendingEdit: edit}
	s := &service{usage: &usageState{items: []allowance{{Policy: quota.Policy{ID: n.ID}}}}}
	// A directory at the destination makes rename fail even when running as root.
	if err := os.MkdirAll(n.selectionPath(), 0700); err != nil {
		t.Fatal(err)
	}
	status := ikuai.RuleStatus{Fingerprint: strings.Repeat("c", 64), Apps: edit.Apps}
	if err := s.publishSelection(n, status, nil); err == nil {
		t.Fatal("reported a successful edit after a failed checkpoint")
	}
	if n.Rule != rule || n.pendingEdit != edit || n.view.Confirmed || len(n.view.Protocols) != 0 {
		t.Fatal("failed checkpoint discarded recovery information or published the new scope")
	}
}
