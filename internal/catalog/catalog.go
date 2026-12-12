// Package catalog indexes public application names and attaches observed IDs.
// The upstream comparison table contains labels, not traffic signatures.
package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"lansteward/internal/ikuai"
)

const (
	source  = "https://yun.ikuai8.com/protocol_search.html"
	marker  = "const newProtocolData ="
	maxPage = 4 << 20
	// Reject partial replacements of the known 3,267-leaf catalog.
	minEntries = 2500
)

type Entry struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Subcategory string `json:"subcategory"`
	ID          *int64 `json:"id,omitempty"`
}

type node struct {
	Name     string `json:"name"`
	Children []node `json:"children"`
}

// Fetch reads the 4.x side of the public comparison page without executing scripts.
func Fetch(ctx context.Context) ([]Entry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, fmt.Errorf("prepare catalog request: %w", err)
	}
	client := &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for attempt := 1; ; attempt++ {
		page, retry, err := download(client, req)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil {
			entries, err := parse(page)
			if err != nil {
				return nil, fmt.Errorf("catalog GET %s HTTP 200: %w", source, err)
			}
			if len(entries) < minEntries {
				return nil, fmt.Errorf("catalog GET %s HTTP 200: only %d entries, expected at least %d", source, len(entries), minEntries)
			}
			return entries, nil
		}
		if !retry || attempt >= 3 {
			return nil, fmt.Errorf("catalog GET %s: %w", source, err)
		}
		slog.WarnContext(ctx, "retrying public catalog GET", "source", source, "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 300 * time.Millisecond):
		}
	}
}

func download(client *http.Client, req *http.Request) ([]byte, bool, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("connection failed, check certificate or network (%T)", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status != http.StatusOK {
		return nil, status == 408 || status == 429 || status >= 500, fmt.Errorf("unexpected HTTP %d", status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPage+1))
	if err != nil {
		return nil, true, errors.New("HTTP 200: interrupted response")
	}
	if len(body) > maxPage {
		return nil, false, errors.New("HTTP 200: page exceeds 4 MiB")
	}
	return body, false, nil
}

func parse(page []byte) ([]Entry, error) {
	_, data, found := bytes.Cut(page, []byte(marker))
	if !found || bytes.Contains(data, []byte(marker)) || !utf8.Valid(page) {
		return nil, errors.New("expected one UTF-8 catalog declaration")
	}
	var roots []node
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&roots); err != nil || len(roots) == 0 {
		return nil, errors.New("invalid or empty public catalog JSON")
	}
	var entries []Entry
	seen := make(map[string]bool)
	var visit func(node, string, string, int) error
	visit = func(item node, category, subcategory string, depth int) error {
		if strings.TrimSpace(item.Name) == "" || depth > 3 {
			return errors.New("catalog contains an empty label or unsupported nesting")
		}
		if depth == 1 {
			category = item.Name
		}
		if item.Children == nil {
			if seen[item.Name] {
				return fmt.Errorf("duplicate application name at catalog row %d", len(entries)+1)
			}
			seen[item.Name] = true
			entries = append(entries, Entry{Name: item.Name, Category: category, Subcategory: subcategory})
			return nil
		}
		if len(item.Children) == 0 {
			return errors.New("catalog contains an empty group")
		}
		if depth == 2 {
			subcategory = item.Name
		}
		for _, child := range item.Children {
			if err := visit(child, category, subcategory, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	for _, root := range roots {
		if err := visit(root, "", "", 1); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

// Merge matches exact names, retaining unseen public entries and adding local-only
// applications. No usage data is copied. A non-nil ID can hold zero.
func Merge(entries []Entry, records []ikuai.Record) ([]Entry, error) {
	merged := make([]Entry, len(entries), len(entries)+len(records))
	byName := make(map[string]int, len(entries))
	byID := make(map[int64]string)
	for i, entry := range entries {
		if _, ok := byName[entry.Name]; ok || strings.TrimSpace(entry.Name) == "" || strings.TrimSpace(entry.Category) == "" {
			return nil, fmt.Errorf("catalog row %d has an invalid or duplicate name or missing category", i+1)
		}
		if entry.ID != nil {
			id := *entry.ID
			if _, ok := byID[id]; ok || id < 0 {
				return nil, fmt.Errorf("catalog row %d has a duplicate or invalid application ID", i+1)
			}
			byID[id] = entry.Name
			entry.ID = &id
		}
		byName[entry.Name] = i
		merged[i] = entry
	}
	seen := make(map[string]bool, len(records))
	for i, record := range records {
		if seen[record.Name] || strings.TrimSpace(record.Name) == "" || strings.TrimSpace(record.Category) == "" || record.ID < 0 {
			return nil, fmt.Errorf("gateway row %d has a duplicate name or invalid application", i+1)
		}
		seen[record.Name] = true
		id := record.ID
		if name, ok := byID[id]; ok && name != record.Name {
			return nil, fmt.Errorf("gateway row %d has a conflicting ID", i+1)
		}
		byID[id] = record.Name
		index, ok := byName[record.Name]
		if !ok {
			merged = append(merged, Entry{Name: record.Name, Category: record.Category, Subcategory: record.Subcategory, ID: &id})
			continue
		}
		previous := merged[index]
		if previous.ID != nil && *previous.ID != id {
			return nil, fmt.Errorf("gateway row %d conflicts with the catalog ID", i+1)
		}
		// A one-level public leaf uses its own name as a placeholder category.
		if previous.Category != previous.Name && previous.Category != record.Category ||
			previous.Subcategory != "" && record.Subcategory != "" && previous.Subcategory != record.Subcategory {
			return nil, fmt.Errorf("gateway row %d conflicts with catalog classification", i+1)
		}
		merged[index].ID = &id
	}
	return merged, nil
}
