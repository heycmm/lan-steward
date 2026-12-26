package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"lansteward/internal/gateway"
	"lansteward/internal/ikuai"
	"lansteward/internal/meter"
	"lansteward/internal/quota"
)

func TestNativePendingIsolation(t *testing.T) {
	t.Chdir(t.TempDir())
	const owner, peer, mac = "192.0.2.209", "192.0.2.42", "02:00:00:00:00:09"
	idx, err := compile(seed(), nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	bound := quota.Policy{ID: "native", Clients: []string{owner}, Apps: []string{"NetFlix"},
		Enabled: true, Clock: quota.ClockTraffic, DailySeconds: 3600, SessionSeconds: 120, RestSeconds: 60}
	local := bound
	local.ID, local.Clients = "local", []string{peer}
	pending := quota.Tick(bound, quota.State{}, now)
	pending.Used, pending.SessionUsed, pending.EstimatedToday, pending.Pending = 315, 120, 5, true
	record := allowance{Policy: bound, MAC: mac, State: pending}
	live := activity{LastAt: now - 1, LastApps: []string{"NetFlix"}, History: "1"}
	s := &service{
		cfg: settings{Config: gateway.Config{Clients: []string{owner, peer}}}, index: idx,
		native: []*nativeTimer{{nativeBinding: nativeBinding{Client: owner, ID: bound.ID, Rule: ikuai.NativeRule{ID: 7, MAC: mac}}}},
		usage: &usageState{mode: "packet", activity: map[string]activity{bound.ID: live},
			items: []allowance{record, {Policy: local, State: pending}}},
	}
	if err := s.validateLimits(s.usage.items, idx); err != nil {
		t.Fatal(err)
	}
	// Both breaks are pending when the local meter acknowledges its own scope.
	if err := s.advance(&meter.Sample{At: now, OK: true}, now); err != nil {
		t.Fatal(err)
	}
	view := s.usageView()
	if !s.usage.confirmed || !view.Policies[1].Confirmed || view.Policies[1].State.RestUntil != now+60 ||
		view.Policies[0].Confirmed || view.Policies[0].Native == nil || view.Policies[0].State != pending {
		t.Fatal("local acknowledgement crossed the native break boundary")
	}
	if len(s.quotaDeny) != 1 || !s.quotaDeny[appKey{peer, "NetFlix"}] {
		t.Fatal("local DNS enforcement must contain only the local client")
	}

	duplicate := bound
	duplicate.ID, duplicate.Apps = "", []string{"Hulu"}
	moved := bound
	moved.Clients = []string{peer}
	changed := bound
	changed.Apps = []string{"Hulu"}
	for _, edit := range []struct {
		action string
		policy quota.Policy
	}{
		{"save", duplicate}, {"delete", bound}, {"save", moved}, {"save", changed},
	} {
		if s.commitEdit(quotaChange{action: edit.action, policy: edit.policy, until: 0}) == nil {
			t.Fatal("accepted a duplicate client, deletion or retargeting of the native binding")
		}
	}
	// A valid local edit must preserve both the in-memory and durable native state.
	local.DailySeconds++
	if err := s.commitEdit(quotaChange{action: "save", policy: local, until: 0}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(quotaFile)
	if err != nil {
		t.Fatal(err)
	}
	var saved checkpoint
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Items) != 2 || !reflect.DeepEqual(saved.Items[0], record) || !reflect.DeepEqual(s.usage.items[0], record) ||
		!reflect.DeepEqual(s.usage.activity[bound.ID], live) || saved.Items[1].Policy.DailySeconds != local.DailySeconds {
		t.Fatal("editing a local quota changed native timing, scope or pending state")
	}
}

func TestNativeOnlyBindings(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("STEWARD_METER_PIPE", "")
	t.Setenv("STEWARD_METER", "off")
	t.Setenv("IKUAI_TOKEN_FILE", "")
	t.Setenv("IKUAI_TOKEN", "test-only")
	t.Setenv("IKUAI_URL", "https://router.invalid")
	t.Setenv("IKUAI_TLS_NAME", "")
	idx, err := compile(seed(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings{Config: gateway.Config{Address: "192.0.2.9/24", Interface: "eth0", Upstream: "192.0.2.3", Router: "192.0.2.2", LANAccess: true}}
	first := nativeBinding{Client: "192.0.2.42", ID: "first", Rule: ikuai.NativeRule{ID: 7, MAC: "02:00:00:00:00:ab", Fingerprint: strings.Repeat("a", 64)}}
	second := nativeBinding{Client: "192.0.2.43", ID: "second", Rule: ikuai.NativeRule{ID: 8, MAC: "02:00:00:00:00:cd", Fingerprint: strings.Repeat("b", 64)}}
	const path = "timers.json"
	if err := writePrivate(path, first); err != nil {
		t.Fatal(err)
	}
	legacy := &service{cfg: cfg, index: idx}
	if err := legacy.bindNative(path); err != nil || !legacy.isNative(first.ID) {
		t.Fatalf("cannot restore single-device binding: %v", err)
	}
	dupID, dupIP, dupMAC, dupRule := second, second, second, second
	dupID.ID, dupIP.Client, dupMAC.Rule.MAC, dupRule.Rule.ID = first.ID, first.Client, "02-00-00-00-00-AB", first.Rule.ID
	for field, duplicate := range map[string]nativeBinding{"policy": dupID, "address": dupIP, "MAC": dupMAC, "rule": dupRule} {
		if err := writePrivate(path, []nativeBinding{first, duplicate}); err != nil {
			t.Fatal(err)
		}
		if err := (&service{cfg: cfg, index: idx}).bindNative(path); err == nil {
			t.Fatalf("accepted duplicate %s", field)
		}
	}
	// Binding order intentionally differs from the durable quota order.
	if err := writePrivate(path, []nativeBinding{second, first}); err != nil {
		t.Fatal(err)
	}
	s := &service{cfg: cfg, index: idx}
	if err := s.bindNative(path); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Unix() + 120
	p := quota.Policy{ID: first.ID, Clients: []string{first.Client}, Apps: []string{"NetFlix"}, Enabled: true, Clock: quota.ClockTraffic, DailySeconds: 3600, SessionSeconds: 120, RestSeconds: 180}
	other := p
	other.ID, other.Clients = second.ID, []string{second.Client}
	cp := checkpoint{Items: []allowance{
		{Policy: p, MAC: first.Rule.MAC, State: quota.State{Used: 305, SessionUsed: 120, RestUntil: until}},
		{Policy: other, MAC: second.Rule.MAC, State: quota.State{Used: 51, SessionUsed: 17}},
	}}
	if err := writePrivate(quotaFile, cp); err != nil {
		t.Fatal(err)
	}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	if s.usage.mode != "off" || len(s.localQuotas(s.usage.items)) != 0 || len(s.quotaDeny) != 0 || len(s.nativeClients()) != 2 {
		t.Fatal("native-only service retained local enforcement")
	}
	one, two := s.timerFor(first.ID), s.timerFor(second.ID)
	if one == nil || two == nil || one == two || one.position(s.usage) != 0 || two.position(s.usage) != 1 {
		t.Fatal("native bindings did not follow the persisted quota IDs")
	}
	one.view.Ready, two.view.Ready = true, true
	two.view.Confirmed, two.view.Enabled = true, true
	if s.usageView().Healthy {
		t.Fatal("one confirmed binding hid another unverified rule")
	}
	if err := s.commitEdit(quotaChange{action: "resume", policy: p, until: until}); err == nil {
		t.Fatal("another timer confirmed the break")
	}
	one.view.Confirmed, one.view.Enabled, two.view.Enabled = true, true, false
	status := s.usageView()
	if !status.Healthy {
		t.Fatal("native-only service requires a local meter or online clients")
	}
	view := status.Policies
	if !view[0].Confirmed || view[1].Confirmed || view[0].Native == nil || view[1].Native == nil || view[0].Native.RuleID != first.Rule.ID || view[1].Native.RuleID != second.Rule.ID {
		t.Fatal("rule readbacks crossed native device boundaries")
	}
	if err := s.commitEdit(quotaChange{action: "resume", policy: p, until: until}); err != nil {
		t.Fatal(err)
	}
	other.Enabled = false
	if err := s.commitEdit(quotaChange{action: "save", policy: other, until: 0}); err != nil {
		t.Fatal(err)
	}
	if err := s.initQuotas(); err != nil {
		t.Fatal(err)
	}
	a, b := s.usage.items[0], s.usage.items[1]
	if !a.Policy.Enabled || a.State.Used != 305 || a.State.SessionUsed != 0 || a.State.RestUntil != 0 || b.Policy.Enabled || b.State.Used != 51 || b.State.SessionUsed != 17 {
		t.Fatal("resuming one timer or disabling the other changed independent balances")
	}
}
