package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAndroidReleaseAndDownloadShareDigest(t *testing.T) {
	cfg := testConfig(t)
	ui := openTestUI(t, cfg)
	ui.request(t, "GET", "/admin/android", "", nil, nil, 401)
	reply, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	cookie := reply.Cookies()[0]
	data := []byte("android")
	record := androidRelease{Version: "1.2.3", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Notes: []string{"New version"}}
	b, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(cfg.downloads, releaseName), b, 0600); err != nil {
		t.Fatal(err)
	}
	_, read := ui.request(t, "GET", "/admin/android", "", cookie, nil, 200)
	var loaded androidRelease
	if json.Unmarshal(read, &loaded) != nil || loaded.Version != record.Version || loaded.SHA256 != record.SHA256 {
		t.Fatal("unexpected release")
	}
	for _, url := range []string{"/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk"} {
		r, body := ui.request(t, "GET", url, "", cookie, nil, 200)
		if r.Header.Get("Content-Disposition") != `attachment; filename="LAN-Steward-1.2.3.apk"` || string(body) != string(data) {
			t.Fatal("wrong download")
		}
	}
	if err = os.WriteFile(filepath.Join(cfg.downloads, apkName), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"/admin/android", "/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk"} {
		ui.request(t, "GET", url, "", cookie, nil, 503)
	}
}
