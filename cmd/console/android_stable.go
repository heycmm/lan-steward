package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const stableAPKPackage = "me.czx.ikuainexus"
const maxAndroidAPK = 64 << 20

var androidDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var invalidStableRelease = errors.New("invalid stable Android release")

// The optional mount is only the published, already signature-verified LAN
// stable channel, not the staging area, other applications, or signing keys.
func validateStableConfig(dir, signer string) error {
	if dir == "" && signer == "" {
		return nil // Existing standalone APK installations remain supported.
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !androidDigest.MatchString(signer) {
		return errors.New("STEWARD_ANDROID_STABLE_DIR and STEWARD_ANDROID_STABLE_SIGNER_SHA256 require an absolute published directory and an original certificate SHA-256")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("published Android directory unavailable")
	}
	return nil
}

type stableAndroidManifest struct {
	schema, versionCode               int64
	packageName, channel, version     string
	size, arm64Size                   int64
	digest, signer, file, arm64Digest string
	notes                             *string
}

// Decode exact v1 field names and reject duplicates as well as unknown fields.
// A partial arm64 variant is invalid even when serving the universal artifact.
func decodeStableManifest(r io.Reader, signer string) (stableAndroidManifest, error) {
	var m stableAndroidManifest
	d := json.NewDecoder(r)
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return m, invalidStableRelease
	}
	fields := map[string]any{
		"schemaVersion": &m.schema, "packageName": &m.packageName, "channel": &m.channel,
		"versionCode": &m.versionCode, "versionName": &m.version, "apkSize": &m.size,
		"apkSha256": &m.digest, "signerSha256": &m.signer, "apkFile": &m.file,
		"releaseNotes": &m.notes, "arm64ApkSha256": &m.arm64Digest, "arm64ApkSize": &m.arm64Size,
	}
	seen := make(map[string]bool, len(fields))
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		value, known := fields[key]
		if err != nil || !ok || !known || seen[key] || d.Decode(value) != nil {
			return m, invalidStableRelease
		}
		seen[key] = true
	}
	token, err = d.Token()
	if err != nil || token != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return m, invalidStableRelease
	}
	arm64 := seen["arm64ApkSha256"] && seen["arm64ApkSize"]
	if (len(seen) != 10 && len(seen) != 12) || seen["arm64ApkSha256"] != seen["arm64ApkSize"] ||
		arm64 && (!androidDigest.MatchString(m.arm64Digest) || m.arm64Digest == m.digest || m.arm64Size <= 0 || m.arm64Size > maxAndroidAPK) ||
		m.schema != 1 || m.packageName != stableAPKPackage || m.channel != "stable" ||
		m.versionCode <= 0 || m.versionCode > 2147483647 || !androidVersion.MatchString(m.version) ||
		m.size <= 0 || m.size > maxAndroidAPK || !androidDigest.MatchString(m.digest) ||
		!androidDigest.MatchString(signer) || m.signer != signer || m.file != m.digest+".apk" ||
		m.notes == nil || len(*m.notes) > 4096 {
		return m, invalidStableRelease
	}
	// With any variant present, all ten required keys still have to be present.
	for _, key := range []string{"schemaVersion", "packageName", "channel", "versionCode", "versionName", "apkSize", "apkSha256", "signerSha256", "apkFile", "releaseNotes"} {
		if !seen[key] {
			return m, invalidStableRelease
		}
	}
	return m, nil
}

func openStableRegular(dir, name string, max int64) (*os.File, int64, error) {
	if filepath.Base(name) != name || name == "." || name == ".." {
		return nil, 0, invalidStableRelease
	}
	before, err := os.Lstat(filepath.Join(dir, name))
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > max {
		return nil, 0, invalidStableRelease
	}
	f, err := openStableLeaf(dir, name)
	if err != nil {
		return nil, 0, invalidStableRelease
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) || info.Size() != before.Size() {
		f.Close()
		return nil, 0, invalidStableRelease
	}
	return f, info.Size(), nil
}

func openStableAPK(dir, signer string) (*os.File, androidRelease, error) {
	var release androidRelease
	meta, size, err := openStableRegular(dir, "latest.json", 8192)
	if err != nil {
		return nil, release, err
	}
	defer meta.Close()
	m, err := decodeStableManifest(io.NewSectionReader(meta, 0, size), signer)
	if err != nil {
		return nil, release, err
	}
	apk, size, err := openStableRegular(dir, m.file, maxAndroidAPK)
	if err != nil {
		return nil, release, err
	}
	h := sha256.New()
	if size != m.size {
		apk.Close()
		return nil, release, invalidStableRelease
	}
	if _, err := io.CopyN(h, io.NewSectionReader(apk, 0, size), size); err != nil || hex.EncodeToString(h.Sum(nil)) != m.digest {
		apk.Close()
		return nil, release, invalidStableRelease
	}
	notes := []string{}
	if text := strings.TrimSpace(*m.notes); text != "" {
		notes = append(notes, text)
	}
	return apk, androidRelease{Version: m.version, SHA256: m.digest, Size: size, Notes: notes}, nil
}
