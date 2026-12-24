package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Run this alongside the normal test suite as a non-root container UID.
// A caller holding directory read permissions would mask the production bug.
func TestStableAndroidSearchOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("needs unprivileged UID for permission regression")
	}
	cfg := testConfig(t)
	cfg.stableDir, cfg.stableSigner = t.TempDir(), strings.Repeat("a", 64)
	payload := []byte("verified search-only Android fixture")
	m := stableFixture(t, cfg.stableDir, 13, "2.1.1", payload)
	m["arm64ApkSha256"], m["arm64ApkSize"] = strings.Repeat("b", 64), 1
	writeStableManifest(t, cfg.stableDir, m)
	if err := os.Chmod(cfg.stableDir, 0111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfg.stableDir, 0700) })
	if _, err := os.ReadDir(cfg.stableDir); !os.IsPermission(err) {
		t.Fatalf("directory unexpectedly enumerable: %v", err)
	}
	if _, err := os.OpenInRoot(cfg.stableDir, "latest.json"); !os.IsPermission(err) {
		t.Fatalf("old reader should fail: %v", err)
	}
	ui := openTestUI(t, cfg)
	ui.request(t, "GET", "/admin/android", "", nil, nil, 401)
	r, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	cookie := r.Cookies()[0]
	_, b := ui.request(t, "GET", "/admin/android", "", cookie, nil, 200)
	var release androidRelease
	if err := json.Unmarshal(b, &release); err != nil || release.Version != "2.1.1" || release.SHA256 != fmt.Sprintf("%x", sha256.Sum256(payload)) {
		t.Fatal("metadata mismatch")
	}
	for _, route := range []string{"/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk"} {
		_, b = ui.request(t, "GET", route, "", cookie, nil, 200)
		if string(b) != string(payload) {
			t.Fatal("wrong payload")
		}
	}
	if err := os.Chmod(cfg.stableDir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(cfg.stableDir, "latest.json")
	if err := os.Rename(manifest, filepath.Join(cfg.stableDir, "shadow.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("shadow.json", manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg.stableDir, 0111); err != nil {
		t.Fatal(err)
	}
	ui.request(t, "GET", "/admin/android", "", cookie, nil, 503)
	ui.request(t, "GET", "/downloads/lan-steward.apk", "", cookie, nil, 503)
}

// A root-owned 0711 directory with public read of exact immutable filenames
// mirrors the publisher's mode and UID separation. The actual container build
// runs this with UID 10001; no application login or data is used.
func TestStableAndroidPublishedDirectoryUID(t *testing.T) {
	dir := os.Getenv("STEWARD_TEST_PUBLISHED_DIR")
	if dir == "" {
		t.Skip("container-owned 0711 fixture not provided")
	}
	if os.Geteuid() != 10001 {
		t.Fatalf("unexpected console UID: %d", os.Geteuid())
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0711 {
		t.Fatalf("bad publisher directory permissions: %v", err)
	}
	if _, err := os.ReadDir(dir); !os.IsPermission(err) {
		t.Fatalf("publisher directory should not be enumerable: %v", err)
	}
	cfg := testConfig(t)
	cfg.stableDir, cfg.stableSigner = dir, strings.Repeat("a", 64)
	ui := openTestUI(t, cfg)
	ui.request(t, "GET", "/admin/android", "", nil, nil, 401)
	r, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	_, b := ui.request(t, "GET", "/admin/android", "", r.Cookies()[0], nil, 200)
	var release androidRelease
	if err := json.Unmarshal(b, &release); err != nil || release.Version != "2.1.1" {
		t.Fatal("metadata mismatch")
	}
	for _, route := range []string{"/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk"} {
		ui.request(t, "GET", route, "", nil, nil, 401)
		_, b = ui.request(t, "GET", route, "", r.Cookies()[0], nil, 200)
		if string(b) != "root-owned publication fixture" || release.Size != int64(len(b)) || release.SHA256 != fmt.Sprintf("%x", sha256.Sum256(b)) {
			t.Fatal("wrong complete download")
		}
	}
}
