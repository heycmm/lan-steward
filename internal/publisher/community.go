package publisher

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/net/publicsuffix"

	"lansteward/internal/feed"
)

type spec struct {
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Subcategory string   `json:"subcategory"`
	Files       []string `json:"files"`
	Suffix      []string `json:"suffix"`
	Exact       []string `json:"exact"`
}

type claim struct {
	app                   int
	manual, suffix, exact bool
}

var sourceName = regexp.MustCompile(`^[a-z0-9!][a-z0-9!-]{0,127}$`)

// community keeps an explicit host authoritative even when an automatic suffix
// for the same application would expand its scope.
func community(archive []byte, specs []spec) ([]feed.Rule, error) {
	if len(specs) == 0 || len(specs) > 4096 {
		return nil, errors.New("expected 1 to 4096 application specs")
	}
	rules := make([]feed.Rule, len(specs))
	owners := make(map[string]claim)
	files := make(map[string]int)
	names := make(map[string]bool)
	for i, s := range specs {
		if strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.Category) == "" || names[s.Name] {
			return nil, fmt.Errorf("spec %d: duplicate or missing application name or category", i+1)
		}
		names[s.Name] = true
		rules[i] = feed.Rule{Name: s.Name, Category: s.Category, Subcategory: s.Subcategory, Suffix: []string{}, Exact: []string{}}
		for _, raw := range s.Files {
			file := strings.TrimPrefix(raw, "data/")
			if !sourceName.MatchString(file) {
				return nil, fmt.Errorf("spec %d: invalid community file name", i+1)
			}
			if prior, ok := files[file]; ok && prior != i {
				files[file] = -1
			} else {
				files[file] = i
			}
		}
		for group, domains := range [][]string{s.Suffix, s.Exact} {
			for _, host := range domains {
				if !feed.ValidDomain(host) {
					return nil, fmt.Errorf("spec %d: invalid manual domain %q", i+1, host)
				}
				c, ok := owners[host]
				if ok && c.app != i {
					return nil, fmt.Errorf("manual domain %s conflicts in specs %d and %d", host, c.app+1, i+1)
				}
				owners[host] = claim{app: i, manual: true, suffix: c.suffix || group == 0, exact: c.exact || group == 1}
			}
		}
	}
	if len(files) > 0 {
		err := readCommunity(archive, files, func(app int, host string, kind string) {
			c, ok := owners[host]
			if c.manual {
				return
			}
			if ok && c.app != app {
				app = -1
			}
			suffix := c.suffix || kind == "domain"
			owners[host] = claim{app: app, suffix: suffix, exact: !suffix}
		})
		if err != nil {
			return nil, err
		}
	}
	for host, c := range owners {
		if c.app < 0 {
			continue
		}
		r := &rules[c.app]
		if c.suffix {
			r.Suffix = append(r.Suffix, host)
		}
		if c.exact {
			r.Exact = append(r.Exact, host)
		}
	}
	for _, r := range rules {
		if len(r.Suffix)+len(r.Exact) == 0 {
			return nil, fmt.Errorf("no eligible domains remain for %s", r.Name)
		}
		sort.Strings(r.Suffix)
		sort.Strings(r.Exact)
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].Name < rules[j].Name })
	return rules, nil
}

// Read only requested regular files, in memory, from a codeload archive.
func readCommunity(archive []byte, files map[string]int, emit func(int, string, string)) error {
	if len(archive) > 8<<20 || len(files) > 4096 {
		return errors.New("expected an archive up to 8 MiB and at most 4096 sources")
	}
	z, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fmt.Errorf("open community gzip: %w", err)
	}
	defer z.Close()
	stream := &io.LimitedReader{R: z, N: (32 << 20) + 1}
	t := tar.NewReader(stream)
	seen := make(map[string]bool)
	licensed := false
	var archiveRoot string
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read community archive: %w", err)
		}
		root, rel, ok := strings.Cut(h.Name, "/")
		if !ok || root == "" || root == "." || root == ".." {
			continue
		}
		if archiveRoot == "" {
			archiveRoot = root
		}
		if archiveRoot != root {
			return errors.New("unexpected community archive root")
		}
		if rel == "LICENSE" {
			if licensed || h.Typeflag != tar.TypeReg || h.Size != int64(len(license)) {
				return errors.New("unexpected community license file")
			}
			b, err := io.ReadAll(t)
			if err != nil || !bytes.Equal(b, license) {
				return errors.New("community license changed, review required")
			}
			licensed = true
			continue
		}
		name, ok := strings.CutPrefix(rel, "data/")
		app, wanted := files[name]
		if !ok || !wanted {
			continue
		}
		if seen[name] || h.Typeflag != tar.TypeReg || h.Size < 1 || h.Size > 1<<20 {
			return fmt.Errorf("data/%s must be one nonempty regular file up to 1 MiB", name)
		}
		sc := bufio.NewScanner(t)
		for sc.Scan() {
			line, _, _ := strings.Cut(sc.Text(), "#")
			parts := strings.Fields(line)
			if len(parts) == 0 {
				continue
			}
			seen[name] = true
			kind, host, ok := strings.Cut(parts[0], ":")
			if !ok {
				kind, host = "domain", parts[0]
			}
			if kind != "domain" && kind != "full" {
				continue
			}
			if strings.IndexFunc(host, func(r rune) bool { return r >= 128 }) >= 0 {
				continue
			}
			host = strings.TrimSuffix(strings.ToLower(host), ".")
			if !feed.ValidDomain(host) || sharedRoot(host) {
				continue
			}
			if _, icann := publicsuffix.PublicSuffix(host); !icann && kind == "domain" {
				continue
			}
			emit(app, host, kind)
		}
		if err := sc.Err(); err != nil {
			return fmt.Errorf("read data/%s: %w", name, err)
		}
		if !seen[name] {
			return fmt.Errorf("empty source data/%s", name)
		}
	}
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return fmt.Errorf("verify community gzip: %w", err)
	}
	if stream.N == 0 {
		return errors.New("expanded community archive exceeds 32 MiB")
	}
	if !licensed {
		return errors.New("missing community license")
	}
	for name := range files {
		if !seen[name] {
			return fmt.Errorf("missing community source data/%s", name)
		}
	}
	return nil
}

// Exclude infrastructure roots that span unrelated services or user tenants.
// A more specific service host can still be separately attributed.
func sharedRoot(host string) bool {
	switch host {
	case "github.io", "githubusercontent.com", "githubassets.com", "cloudfront.net", "amazonaws.com", "amazonaws.com.cn",
		"cloudflare.com", "cloudflare.net", "googleapis.com", "gstatic.com", "ggpht.com", "ggpht.cn", "google.com", "google.cn",
		"googleusercontent.com", "googlesyndication.com", "google-analytics.com", "doubleclick.net", "googleadservices.com",
		"apple.com", "icloud.com", "microsoft.com", "live.com", "windows.net", "windows.com", "azure.com", "azureedge.net",
		"qq.com", "baidu.com", "alibaba.com", "bytecdn.cn", "bytedance.com", "byteimg.com", "myqcloud.com", "qcloud.com",
		"aliyuncs.com", "alicdn.com", "akamaized.net", "akamai.net", "akamaihd.net", "fastly.net", "cdn.cloudflare.net",
		"cloudflareinsights.com", "cloudflare-dns.com", "amazon.com", "s3.amazonaws.com", "pages.dev", "workers.dev",
		"vercel.app", "netlify.app", "appspot.com", "blogspot.com", "wordpress.com", "herokuapp.com", "notion.site":
		return true
	}
	return false
}
