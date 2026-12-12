package ikuai

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/publicsuffix"
)

const visitsPath = "/api/v4.0/log/url-visits"

type Candidate struct {
	Name   string `json:"name"`
	Domain string `json:"domain"`
	Count  int    `json:"count"`
}

type visit struct {
	Name string `json:"appname"`
	Host string `json:"host"`
}

// Candidates reads at most one page of visits for human review. Domain associations
// are local observations, never authorized rules or verified DPI signatures.
func Candidates(ctx context.Context, cfg Config) ([]Candidate, error) {
	return candidates(ctx, cfg, nil)
}

func candidates(ctx context.Context, cfg Config, roots *x509.CertPool) ([]Candidate, error) {
	client, base, err := gatewayClient(cfg, roots)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	result, err := getPage(ctx, client, base+visitsPath, cfg.Token, 1)
	if err != nil {
		return nil, fmt.Errorf("iKuai GET %s page 1 limit %d: %w", visitsPath, pageSize, err)
	}
	if result.Visits == nil || len(result.Visits) > pageSize {
		return nil, errors.New("iKuai visits page 1 HTTP 200: missing or oversized data array")
	}
	observed := make(map[string]Candidate)
	for _, row := range result.Visits {
		host, ok := NormalizeHost(row.Host)
		if !ok {
			continue
		}
		item, exists := observed[host]
		if !exists {
			item = Candidate{Name: row.Name, Domain: host}
		}
		if row.Name != item.Name {
			item.Name = ""
		}
		item.Count++
		observed[host] = item
	}
	out := make([]Candidate, 0, len(observed))
	for _, item := range observed {
		if item.Count >= 2 && strings.TrimSpace(item.Name) != "" && strings.IndexFunc(item.Name, unicode.IsControl) < 0 {
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Domain < out[j].Domain
	})
	return out, nil
}

var hostnamePattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+([a-z]{2,63}|xn--[a-z0-9-]{0,58}[a-z0-9])$`)

// NormalizeHost accepts bare DNS authorities and HTTP(S) origins only. Parse the
// raw ASCII authority without URL decoding so no escaped path or userinfo is lost.
func NormalizeHost(raw string) (string, bool) {
	const maxLength = len("https://") + 253 + len(".:65535/")
	if len(raw) > maxLength {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] >= 128 {
			return "", false
		}
	}
	authority := strings.ToLower(raw)
	if scheme, rest, ok := strings.Cut(authority, "://"); ok {
		if scheme != "http" && scheme != "https" {
			return "", false
		}
		authority = strings.TrimSuffix(rest, "/")
	}
	host, port, hasPort := strings.Cut(authority, ":")
	if hasPort {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || len(port) > 5 || number == 0 {
			return "", false
		}
	}
	host = strings.TrimSuffix(host, ".")
	if !publicHost(host) {
		return "", false
	}
	return host, true
}

func publicHost(host string) bool {
	if len(host) > 253 || !hostnamePattern.MatchString(host) {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	// Unmanaged TLDs fall back to one non-ICANN label. A listed private
	// suffix can still have a valid registrable host beneath it.
	suffix, icann := publicsuffix.PublicSuffix(host)
	if !icann && !strings.Contains(suffix, ".") {
		return false
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil {
		return false
	}
	for _, suffix := range []string{"localhost", "local", "lan", "home", "internal", "corp", "test", "example", "invalid", "arpa", "onion", "alt", "example.com", "example.net", "example.org"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return false
		}
	}
	return true
}
