package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"time"
)

const releaseName = "lan-steward.json"

var androidVersion = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)

type androidRelease struct {
	Version string   `json:"version"`
	SHA256  string   `json:"sha256"`
	Size    int64    `json:"size"`
	Notes   []string `json:"notes"`
}

// Resolve the metadata and the actual download against the same open file.
// Existing standalone APK mounts still work without release notes.
func inspectPackage(dir string, apk *os.File, size int64) (androidRelease, error) {
	meta, err := os.OpenInRoot(dir, releaseName)
	if errors.Is(err, os.ErrNotExist) {
		return androidRelease{Size: size, Notes: []string{}}, nil
	}
	if err != nil {
		return androidRelease{}, err
	}
	defer meta.Close()
	info, err := meta.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return androidRelease{}, errors.New("invalid release file")
	}
	var release androidRelease
	d := json.NewDecoder(io.LimitReader(meta, 8193))
	d.DisallowUnknownFields()
	if d.Decode(&release) != nil || d.Decode(new(any)) != io.EOF || !androidVersion.MatchString(release.Version) || len(release.Notes) > 6 || release.Size != size || size > 64<<20 {
		return androidRelease{}, errors.New("invalid Android release metadata")
	}
	h := sha256.New()
	if _, err = io.CopyN(h, io.NewSectionReader(apk, 0, size), size); err != nil || hex.EncodeToString(h.Sum(nil)) != release.SHA256 {
		return androidRelease{}, errors.New("Android release digest mismatch")
	}
	return release, nil
}

func (s *consoleServer) android(w http.ResponseWriter, r *http.Request) {
	if s.cfg.stableDir != "" {
		f, release, err := openStableAPK(s.cfg.stableDir, s.cfg.stableSigner)
		if err != nil {
			reject(w, 503, "正式安卓安装包暂不可用，请核对私有发布清单")
			return
		}
		defer f.Close()
		serveAndroid(w, r, f, release)
		return
	}
	f, err := os.OpenInRoot(s.cfg.downloads, apkName)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		http.NotFound(w, r)
		return
	}
	release, err := inspectPackage(s.cfg.downloads, f, info.Size())
	if err != nil {
		reject(w, 503, "安卓安装包校验失败，请在 NAS 上核对发布文件")
		return
	}
	serveAndroid(w, r, f, release)
}

func serveAndroid(w http.ResponseWriter, r *http.Request, f *os.File, release androidRelease) {
	if r.URL.Path == "/admin/android" {
		authJSON(w, 200, release)
		return
	}
	name := apkName
	if release.Version != "" {
		name = fmt.Sprintf("LAN-Steward-%s.apk", release.Version)
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	http.ServeContent(w, r, name, time.Time{}, f)
}
