package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"lansteward/internal/catalog"
	"lansteward/internal/feed"
	"lansteward/internal/gateway"
)

type settings struct {
	gateway.Config
	DNS    string            `json:"dns"`
	Budget int64             `json:"budget"`
	Hosts  map[string]string `json:"hosts"`
}

func config() (settings, error) {
	if data, ok := os.LookupEnv("STEWARD_GATEWAY_JSON"); ok {
		if _, err := os.Stat("config.json"); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return settings{}, fmt.Errorf("check config.json: %w", err)
			}
			return settings{}, errors.New("choose either STEWARD_GATEWAY_JSON or config.json")
		}
		return parseConfig(strings.NewReader(data))
	}
	file, err := os.Open("config.json")
	if err != nil {
		return settings{}, fmt.Errorf("copy config.example.json and set your LAN parameters: %w", err)
	}
	defer file.Close()
	return parseConfig(file)
}

func parseConfig(input io.Reader) (settings, error) {
	var c settings
	d := json.NewDecoder(input)
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, fmt.Errorf("invalid gateway settings: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return c, errors.New("unexpected data after gateway settings")
	}
	if err := gateway.Validate(c.Config); err != nil {
		return c, err
	}
	ip, err := netip.ParseAddr(c.DNS)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip == netip.MustParsePrefix(c.Address).Addr() {
		return c, errors.New("dns must be a distinct IPv4 unicast address")
	}
	for _, client := range c.Clients {
		if client == c.DNS {
			return c, errors.New("the DNS upstream cannot be a managed client")
		}
	}
	if c.Budget < 0 {
		return c, errors.New("budget must be zero or a positive query count")
	}
	return c, nil
}

type snapshot struct {
	nativeEntries []catalog.Entry
	localHosts    map[string]string
	Templates     *templateSnapshot
	Document      feed.Document
	Source        string
	Updated       time.Time
	Entries       []catalog.Entry
}

// A local pattern can only match one DNS label below a fixed site.
// Exact host mappings and signed suffixes always take precedence.
type hostFamily struct {
	label *regexp.Regexp
	app   catalog.Entry
}

type index struct {
	nativeMembers map[string][]string
	localNames    map[string]bool
	families      map[string]hostFamily
	version       string
	names         map[string]catalog.Entry
	reviewed      []mapping
	data          snapshot
	exact, suffix map[string]catalog.Entry
	domains       map[string][]string
	groups        map[string][]string
}

func compile(s snapshot, hosts map[string]string) (*index, error) {
	idx := &index{families: make(map[string]hostFamily), version: rand.Text(), data: s, exact: map[string]catalog.Entry{}, suffix: map[string]catalog.Entry{}, domains: map[string][]string{}}
	byName := make(map[string]catalog.Entry, len(s.Entries))
	for _, app := range s.Entries {
		if app.Name == "" || app.Category == "" || byName[app.Name].Name != "" {
			return nil, errors.New("catalog contains missing or duplicate names")
		}
		byName[app.Name] = app
	}
	for _, rule := range s.Document.Rules {
		app, ok := byName[rule.Name]
		if !ok || app.Category != rule.Category || app.Subcategory != rule.Subcategory {
			return nil, errors.New("rule identity differs from the application index")
		}
		for _, domain := range rule.Suffix {
			idx.suffix[domain] = app
			idx.domains[app.Name] = append(idx.domains[app.Name], "*."+domain)
		}
		for _, domain := range rule.Exact {
			idx.exact[domain] = app
			idx.domains[app.Name] = append(idx.domains[app.Name], domain)
		}
	}
	keys := make([]string, 0, len(hosts))
	for host := range hosts {
		keys = append(keys, host)
	}
	slices.Sort(keys)
	for _, host := range keys {
		name := hosts[host]
		app, ok := byName[name]
		if !ok {
			return nil, errors.New("a reviewed host refers to an unknown app, run sync and verify the application name")
		}
		if expr, family := strings.CutPrefix(host, "~"); family {
			label, zone, ok := strings.Cut(expr, ".")
			if !ok || len(label) < 3 || len(label) > 192 || !validHost(zone) || zone != strings.ToLower(zone) {
				return nil, errors.New("invalid local DNS label pattern or parent domain")
			}
			if _, err := publicsuffix.EffectiveTLDPlusOne(zone); err != nil {
				return nil, errors.New("local label pattern requires a private parent below a public suffix")
			}
			if _, exists := idx.families[zone]; exists {
				return nil, errors.New("duplicate local DNS pattern for the same parent")
			}
			pattern, err := regexp.Compile("^(?:" + label + ")$")
			if err != nil || pattern.MatchString("") {
				return nil, errors.New("invalid or empty local DNS label expression")
			}
			idx.families[zone] = hostFamily{label: pattern, app: app}
			idx.domains[name] = append(idx.domains[name], host)
			continue
		}
		if !validHost(host) || host != strings.ToLower(host) {
			return nil, errors.New("hosts requires lower-case ASCII domain names")
		}
		if _, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil {
			return nil, errors.New("public suffix cannot be mapped as a host")
		}
		if old := idx.match(host); old.Name != "" && old.Name != name {
			return nil, errors.New("reviewed host conflicts with an existing application")
		}
		if idx.exact[host].Name == name {
			continue
		}
		idx.exact[host] = app
		idx.domains[name] = append(idx.domains[name], host)
	}
	idx.localNames = make(map[string]bool)
	for host, name := range s.localHosts {
		if app := idx.matchFamily(host); app.Name != "" && app.Name != name {
			return nil, errors.New("local application conflicts with a configured host pattern")
		}
		idx.localNames[name] = true
	}
	for _, domains := range idx.domains {
		slices.Sort(domains)
	}
	idx.nativeMembers = make(map[string][]string)
	for _, app := range s.Entries {
		if idx.localNames[app.Name] {
			continue
		}
		for _, label := range []string{app.Category, app.Subcategory} {
			if label != "" {
				idx.nativeMembers[label] = append(idx.nativeMembers[label], app.Name)
			}
		}
	}
	idx.names = byName
	idx.groups = map[string][]string{"": {}}
	for _, app := range s.Entries {
		if len(idx.domains[app.Name]) > 0 {
			idx.groups[app.Category] = append(idx.groups[app.Category], app.Name)
		}
	}
	return idx, nil
}

func validHost(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	return true
}

// Each step drops a complete label, so notyoutube.com cannot match youtube.com.
func (i *index) match(domain string) catalog.Entry {
	if app, ok := i.exact[domain]; ok {
		return app
	}
	for name := domain; name != ""; {
		if app, ok := i.suffix[name]; ok {
			return app
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return i.matchFamily(domain)
}

func (i *index) matchFamily(domain string) catalog.Entry {
	if label, zone, ok := strings.Cut(domain, "."); ok {
		if family, exists := i.families[zone]; exists && len(label) <= 63 && family.label.MatchString(label) {
			return family.app
		}
	}
	return catalog.Entry{}
}
