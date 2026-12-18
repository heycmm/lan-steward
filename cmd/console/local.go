package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

type device struct {
	IP      string `json:"ip"`
	Name    string `json:"name"`
	MAC     string `json:"mac"`
	Online  bool   `json:"online"`
	Managed bool   `json:"managed"`
	Seen    int64  `json:"seen"`
	Source  string `json:"source"`
}

type deviceList struct {
	Devices  []device `json:"devices"`
	Gateway  string   `json:"gateway"`
	Captured int64    `json:"captured"`
}

type catalogEntry struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Subcategory string `json:"subcategory"`
	ID          *int64 `json:"id,omitempty"`
}

type appGroup struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

type legacyPolicy struct {
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Apps    []string `json:"apps"`
	Groups  []string `json:"groups"`
}

type inventoryCatalog struct {
	Entries  []catalogEntry `json:"entries"`
	Groups   []appGroup     `json:"groups"`
	Legacy   []legacyPolicy `json:"legacy"`
	Captured int64          `json:"captured"`
}

type localFiles struct {
	inventory, logs, sessions string
	namesMu                   sync.Mutex
}

// A missing optional mount is normal. A malformed or inaccessible snapshot is not.
func readSnapshot[T deviceList | inventoryCatalog | map[string]string](file string, empty T) (T, error) {
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return empty, errors.New("invalid inventory file")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return empty, err
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return empty, errors.New("empty inventory")
	}
	err = json.Unmarshal(data, &empty)
	return empty, err
}

func (d device) identity() string {
	mac, err := net.ParseMAC(d.MAC)
	if err != nil && len(d.MAC) == 12 {
		mac, err = hex.DecodeString(d.MAC)
	}
	if err == nil && len(mac) == 6 && mac[0]&1 == 0 && mac.String() != "00:00:00:00:00:00" {
		return "mac:" + mac.String()
	}
	return "ip:" + d.IP
}

func (l *localFiles) saveNames(names map[string]string) error {
	f, err := os.CreateTemp(l.sessions, ".names-")
	if err != nil {
		return err
	}
	err = errors.Join(json.NewEncoder(f).Encode(names), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(l.sessions, "device-names.json"))
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

func (l *localFiles) devices(w http.ResponseWriter, r *http.Request) {
	list, err := readSnapshot(filepath.Join(l.inventory, "devices.json"), deviceList{Devices: []device{}})
	if err != nil || list.Devices == nil {
		reject(w, 500, "无法读取设备清单")
		return
	}
	list.Gateway = os.Getenv("STEWARD_ADDRESS")
	if r.Method == http.MethodPost {
		l.namesMu.Lock()
		defer l.namesMu.Unlock()
	}
	names, err := readSnapshot(filepath.Join(l.sessions, "device-names.json"), map[string]string{})
	if err != nil || names == nil {
		reject(w, 500, "无法读取本地设备名称")
		return
	}
	if r.Method == http.MethodGet {
		for i, d := range list.Devices {
			if name, ok := names[d.identity()]; ok {
				list.Devices[i].Name = name
			}
		}
		authJSON(w, 200, list)
		return
	}
	var input struct {
		IP   string  `json:"ip"`
		Name *string `json:"name"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Name == nil {
		reject(w, 400, "请指定设备地址和名称")
		return
	}
	addr, err := netip.ParseAddr(input.IP)
	if err != nil || !addr.Is4() || !addr.IsGlobalUnicast() {
		reject(w, 400, "设备 IPv4 地址无效")
		return
	}
	name := strings.TrimSpace(*input.Name)
	if utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		reject(w, 400, "设备名称最多 64 个字符，不能包含控制字符")
		return
	}
	key := ""
	for _, d := range list.Devices {
		if d.IP != input.IP {
			continue
		}
		if key != "" && key != d.identity() {
			reject(w, 409, "设备地址归属冲突，请刷新清单")
			return
		}
		key = d.identity()
	}
	if key == "" {
		reject(w, 404, "设备不在清单中，请刷新")
		return
	}
	if name == "" {
		delete(names, key)
	} else {
		names[key] = name
	}
	if err := l.saveNames(names); err != nil {
		reject(w, 500, "无法保存本地设备名称")
		return
	}
	authJSON(w, 200, map[string]bool{"ok": true})
}

var secretPattern = regexp.MustCompile(`(?i)(authorization|bearer|cookie|passw(or)?d|api[_-]?key|private[_ -]?key|access[_-]?key|secret|token|credential|signature|session[_-]?id|\b(key|pwd|password|session|user(name)?|seed|mac|serial|account|phone|email|login|host(name)?|domain)["\s]*[=:]|密码|密钥|口令|令牌|[A-Za-z0-9_+/=-]{32,})`)
var privatePattern = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"]+|[a-z0-9._%+\-]+@[a-z0-9.\-]+|\b[0-9]{1,3}(\.[0-9]{1,3}){3}\b|\b([0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b|([0-9a-f]{0,4}:){3,}[0-9a-f]{0,4}`)

func safeLogLine(raw string) string {
	if len(raw) > 4096 || secretPattern.MatchString(raw) {
		return "[已隐藏敏感或过长的日志]"
	}
	text := strings.Map(func(ch rune) rune {
		if unicode.IsControl(ch) || unicode.Is(unicode.Cf, ch) {
			return ' '
		}
		return ch
	}, raw)
	return privatePattern.ReplaceAllString(text, "[已隐藏]")
}

func tailLogs(file string) ([]string, error) {
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected regular log file")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 1 << 20
	start := max(0, info.Size()-limit)
	data, err := io.ReadAll(io.NewSectionReader(f, start, limit))
	if err != nil {
		return nil, err
	}
	if start > 0 {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	if len(data) == 0 {
		return []string{}, nil
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	lines = lines[max(0, len(lines)-100):]
	for i, line := range lines {
		lines[i] = safeLogLine(line)
	}
	return lines, nil
}

func (l *localFiles) localAdmin(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /admin/devices", "POST /admin/devices/rename":
		l.devices(w, r)
	case "GET /admin/catalog":
		data, err := readSnapshot(filepath.Join(l.inventory, "catalog.json"), inventoryCatalog{Entries: []catalogEntry{}, Groups: []appGroup{}, Legacy: []legacyPolicy{}})
		if err != nil || data.Entries == nil || data.Groups == nil || data.Legacy == nil {
			reject(w, 500, "无法读取应用目录")
			return
		}
		authJSON(w, 200, data)
	case "GET /admin/logs":
		lines, err := tailLogs(filepath.Join(l.logs, "lan-steward.log"))
		if err != nil {
			reject(w, 500, "无法读取网关日志")
			return
		}
		authJSON(w, 200, map[string][]string{"lines": lines})
	default:
		reject(w, 404, "未找到管理接口")
	}
}
