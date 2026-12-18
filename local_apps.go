package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"lansteward/internal/catalog"
	"lansteward/internal/feed"
)

// Local definitions never claim a vendor AppID. Only DNS labels and
// inspected connection hosts may match these applications.
type localApplication struct {
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Subcategory string   `json:"subcategory"`
	Hosts       []string `json:"hosts"`
}

func readLocalApplications(path string) ([]localApplication, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("cannot open STEWARD_LOCAL_APPS_FILE; check the read-only mount and permissions")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > feed.MaxBytes {
		return nil, errors.New("STEWARD_LOCAL_APPS_FILE must be a regular file up to 4 MiB without group or other write access")
	}
	raw, err := io.ReadAll(io.LimitReader(file, feed.MaxBytes+1))
	if err != nil || len(raw) > feed.MaxBytes || !utf8.Valid(raw) {
		return nil, errors.New("cannot read STEWARD_LOCAL_APPS_FILE as bounded UTF-8")
	}
	var apps []localApplication
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&apps) != nil || len(apps) == 0 || decoder.Decode(new(json.RawMessage)) != io.EOF || feed.CheckKeys(json.NewDecoder(bytes.NewReader(raw))) != nil {
		return nil, errors.New("STEWARD_LOCAL_APPS_FILE requires one nonempty JSON array with name, category, subcategory and hosts only")
	}
	return apps, nil
}

func localLabel(s string) bool {
	return s != "" && feed.ValidLabel(s)
}

// Freeze a private overlay with its runtime index. Recompiling reviews uses
// the validated copy. The separately signed Document remains byte-for-byte
// independent of local definitions.
func withLocalApps(data snapshot) (snapshot, error) {
	path := os.Getenv("STEWARD_LOCAL_APPS_FILE")
	if path == "" || data.localHosts != nil {
		return data, nil
	}
	apps, err := readLocalApplications(path)
	if err != nil {
		return snapshot{}, err
	}
	names := make(map[string]bool, len(data.Entries)+len(apps))
	for _, entry := range data.Entries {
		names[strings.ToLower(entry.Name)] = true
	}
	data.Entries = slices.Clone(data.Entries)
	data.localHosts = make(map[string]string)
	for i, a := range apps {
		name := strings.ToLower(a.Name)
		if !localLabel(a.Name) || !localLabel(a.Category) || !localLabel(a.Subcategory) || len(a.Hosts) == 0 {
			return snapshot{}, fmt.Errorf("invalid local application labels or empty host list at row %d", i+1)
		}
		if names[name] {
			return snapshot{}, fmt.Errorf("local application at row %d duplicates an existing name", i+1)
		}
		names[name] = true
		data.Entries = append(data.Entries, catalog.Entry{Name: a.Name, Category: a.Category, Subcategory: a.Subcategory})
		for j, host := range a.Hosts {
			if !validHost(host) || data.localHosts[host] != "" {
				return snapshot{}, fmt.Errorf("invalid or duplicate exact host at local application row %d, host %d", i+1, j+1)
			}
			data.localHosts[host] = a.Name
		}
	}
	return data, nil
}
