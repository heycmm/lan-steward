package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestLocalAdmin(t *testing.T) {
	cfg := testConfig(t)
	t.Setenv("STEWARD_ADDRESS", "192.0.2.9")
	app, err := newConsole(cfg)
	if err != nil {
		t.Fatal(err)
	}
	app.files.inventory = "inventory"
	app.files.logs = "logs"
	ui := testUI{httptest.NewTLSServer(app), app}
	t.Cleanup(ui.Close)
	ui.request(t, "POST", "/admin/devices/rename", `{"ip":"192.0.2.42","name":"tablet"}`, nil, nil, 401)
	login, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	cookie := login.Cookies()[0]
	get := func(route string, out any) {
		t.Helper()
		_, body := ui.request(t, "GET", "/admin/"+route, "", cookie, nil, 200)
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatal(err)
		}
	}
	var list deviceList
	var apps inventoryCatalog
	var log struct {
		Lines []string `json:"lines"`
	}
	get("devices", &list)
	get("catalog", &apps)
	get("logs", &log)
	if list.Devices == nil || apps.Entries == nil || apps.Groups == nil || apps.Legacy == nil || log.Lines == nil {
		t.Fatal("missing optional files must produce arrays")
	}
	for _, dir := range []string{"inventory", "logs"} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const snapshot = `{"captured":123,"devices":[{"ip":"192.0.2.42","name":"original","mac":"02:00:00:00:00:01","online":true},{"ip":"192.0.2.43","name":"anonymous"}]}`
	write("inventory/devices.json", snapshot)
	for _, body := range []string{`{"ip":"192.0.2.42","name":"设备甲"}`, `{"ip":"192.0.2.43","name":"设备乙"}`} {
		ui.request(t, "POST", "/admin/devices/rename", body, cookie, nil, 200)
	}
	if info, err := os.Stat("sessions/device-names.json"); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("device names were not saved privately")
	}
	write("inventory/devices.json", strings.Replace(snapshot, ".42", ".44", 1))
	get("devices", &list)
	if list.Captured != 123 || list.Gateway != "192.0.2.9" || len(list.Devices) != 2 || list.Devices[0].Name != "设备甲" || list.Devices[1].Name != "设备乙" {
		t.Fatal("invalid inventory aliases or gateway")
	}
	ui.request(t, "POST", "/admin/devices/rename", `{"ip":"192.0.2.42","name":"unknown"}`, cookie, nil, 404)
	ui.request(t, "POST", "/admin/devices/rename", `{"ip":"192.0.2.44","name":"`+strings.Repeat("x", 65)+`"}`, cookie, nil, 400)
	ui.request(t, "POST", "/admin/devices/rename", `{"ip":"192.0.2.44","name":""}`, cookie, nil, 200)
	get("devices", &list)
	if list.Devices[0].Name != "original" {
		t.Fatal("clearing alias did not restore inventory name")
	}
	write("inventory/catalog.json", `{"entries":[{"name":"app","id":5,"category":"web","subcategory":"video"}],"groups":[{"name":"g","members":["app"]}],"legacy":[{"name":"limit","enabled":true,"apps":["app"],"groups":["g"]}],"captured":123}`)
	get("catalog", &apps)
	if len(apps.Entries) != 1 || len(apps.Groups) != 1 || len(apps.Legacy) != 1 || apps.Captured != 123 {
		t.Fatal("catalog response incomplete")
	}
	write("inventory/catalog.json", "invalid")
	ui.request(t, "GET", "/admin/catalog", "", cookie, nil, 500)
	var lines bytes.Buffer
	for i := 0; i < 104; i++ {
		fmt.Fprintf(&lines, "event %d\n", i)
	}
	lines.WriteString("authorization: Bearer test-only\nclient=192.0.2.42\n")
	write("logs/lan-steward.log", lines.String())
	get("logs", &log)
	if len(log.Lines) != 100 || log.Lines[0] != "event 6" || strings.Contains(log.Lines[98], "test-only") || strings.Contains(log.Lines[99], "192.0.2.42") {
		t.Fatal("log length or redaction failed")
	}
}
