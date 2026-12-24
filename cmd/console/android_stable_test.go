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

func stableFixture(t *testing.T, dir string, code int, version string, bytes []byte) map[string]any {
	t.Helper()
	sha := fmt.Sprintf("%x", sha256.Sum256(bytes))
	if err := os.WriteFile(filepath.Join(dir, sha+".apk"), bytes, 0600); err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"schemaVersion": 1, "packageName": stableAPKPackage, "channel": "stable",
		"versionCode": code, "versionName": version, "apkSize": len(bytes),
		"apkSha256": sha, "apkFile": sha + ".apk", "signerSha256": strings.Repeat("a", 64),
		"releaseNotes": "verified stable release",
	}
}

func writeStableManifest(t *testing.T, dir string, values map[string]any) {
	t.Helper()
	b, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "latest.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestStableAndroidFollowsPublishedManifest(t *testing.T) {
	cfg := testConfig(t)
	cfg.stableDir, cfg.stableSigner = t.TempDir(), strings.Repeat("a", 64)
	ui := openTestUI(t, cfg)
	for _, route := range []string{"/admin/android", "/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk"} {
		ui.request(t, "GET", route, "", nil, nil, 401)
	}
	r, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	cookie := r.Cookies()[0]
	// The Go service consumes the trusted release publisher's original signer pin
	// and immutable artifact hash. This fixture is not an actual signed APK.
	for i, version := range []string{"2.1.1", "2.1.2"} {
		payload := []byte("published fixture " + version)
		m := stableFixture(t, cfg.stableDir, i+13, version, payload)
		if i == 1 {
			m["arm64ApkSha256"], m["arm64ApkSize"] = strings.Repeat("b", 64), 1
		}
		writeStableManifest(t, cfg.stableDir, m)
		_, b := ui.request(t, "GET", "/admin/android", "", cookie, nil, 200)
		var release androidRelease
		if json.Unmarshal(b, &release) != nil || release.Version != version || release.SHA256 != m["apkSha256"] || release.Size != int64(len(payload)) {
			t.Fatal("wrong published metadata")
		}
		for _, route := range []string{"/downloads/lan-steward.apk", "/downloads/ikuai-nexus.apk"} {
			res, got := ui.request(t, "GET", route, "", cookie, nil, 200)
			if string(got) != string(payload) || res.Header.Get("Content-Disposition") != fmt.Sprintf(`attachment; filename="LAN-Steward-%s.apk"`, version) {
				t.Fatal("download did not follow the same verified manifest")
			}
		}
	}
	if err := os.Remove(filepath.Join(cfg.stableDir, "latest.json")); err != nil {
		t.Fatal(err)
	}
	// A configured channel may not fall back to the obsolete legacy APK.
	ui.request(t, "GET", "/admin/android", "", cookie, nil, 503)
	ui.request(t, "GET", "/downloads/lan-steward.apk", "", cookie, nil, 503)
}

func TestStableAndroidRejectsCorruptOrForeignManifest(t *testing.T) {
	cfg := testConfig(t)
	cfg.stableDir, cfg.stableSigner = t.TempDir(), strings.Repeat("a", 64)
	ui := openTestUI(t, cfg)
	r, _ := ui.request(t, "POST", "/auth/login", signIn, nil, nil, 200)
	cookie := r.Cookies()[0]
	data := []byte("valid immutable artifact")
	base := stableFixture(t, cfg.stableDir, 13, "2.1.1", data)
	fresh := func() map[string]any {
		copy := make(map[string]any, len(base))
		for key, value := range base {
			copy[key] = value
		}
		return copy
	}
	rejectBoth := func(t *testing.T) {
		t.Helper()
		ui.request(t, "GET", "/admin/android", "", cookie, nil, 503)
		ui.request(t, "GET", "/downloads/lan-steward.apk", "", cookie, nil, 503)
	}
	for _, tc := range []struct {
		name, key string
		value     any
	}{
		{"schema", "schemaVersion", 2}, {"package", "packageName", "different.app"},
		{"channel", "channel", "preview"}, {"code", "versionCode", 0}, {"version", "versionName", "2.1"},
		{"signature", "signerSha256", strings.Repeat("c", 64)}, {"digest", "apkSha256", strings.Repeat("C", 64)},
		{"size", "apkSize", len(data) + 1}, {"path", "apkFile", "../escape.apk"},
		{"unknown", "extra", true}, {"partial variant", "arm64ApkSize", 2},
		{"null variant", "arm64ApkSha256", nil}, {"null notes", "releaseNotes", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fresh()
			m[tc.key] = tc.value
			writeStableManifest(t, cfg.stableDir, m)
			rejectBoth(t)
		})
	}
	t.Run("missing required field with variant", func(t *testing.T) {
		m := fresh()
		delete(m, "releaseNotes")
		m["arm64ApkSha256"], m["arm64ApkSize"] = strings.Repeat("b", 64), 1
		writeStableManifest(t, cfg.stableDir, m)
		rejectBoth(t)
	})
	t.Run("duplicate", func(t *testing.T) {
		b, _ := json.Marshal(base)
		b = append([]byte(`{"schemaVersion":1,`), b[1:]...)
		if err := os.WriteFile(filepath.Join(cfg.stableDir, "latest.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
		rejectBoth(t)
	})
	t.Run("wrong bytes", func(t *testing.T) {
		writeStableManifest(t, cfg.stableDir, fresh())
		file := filepath.Join(cfg.stableDir, base["apkFile"].(string))
		if err := os.WriteFile(file, []byte(strings.Repeat("z", len(data))), 0600); err != nil {
			t.Fatal(err)
		}
		rejectBoth(t)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("apk symlink", func(t *testing.T) {
		writeStableManifest(t, cfg.stableDir, fresh())
		file := filepath.Join(cfg.stableDir, base["apkFile"].(string))
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(cfg.stableDir, "other.apk")
		if err := os.WriteFile(target, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, file); err != nil {
			t.Fatal(err)
		}
		rejectBoth(t)
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("manifest symlink", func(t *testing.T) {
		m, _ := json.Marshal(base)
		p := filepath.Join(cfg.stableDir, "latest.json")
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(cfg.stableDir, "other.json")
		if err := os.WriteFile(target, m, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		rejectBoth(t)
	})
}

func TestStableAndroidConfigRequiresVerifiedPinAndMount(t *testing.T) {
	dir := t.TempDir()
	pin := strings.Repeat("a", 64)
	if validateStableConfig("", "") != nil || validateStableConfig(dir, pin) != nil {
		t.Fatal("valid configuration rejected")
	}
	for _, pair := range [][2]string{{dir, ""}, {"", pin}, {"relative", pin}, {dir, "abc"}, {filepath.Join(dir, "missing"), pin}} {
		if validateStableConfig(pair[0], pair[1]) == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}
