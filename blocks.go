package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"slices"
	"time"

	"lansteward/internal/catalog"
)

const blocksFile = ".state/blocks.json"

// Immutable snapshots keyed by client IPv4 and exact application name. New domains
// inherit a block only while the application still has the reviewed identity.
type blockSet map[string]map[string]catalog.Entry

func (s *service) manualDeniedLocked(client string, app catalog.Entry, now time.Time) bool {
	if observeOnly() || s.nativeClient(client) {
		return false
	}
	_, blocked := s.blocks[client][app.Name]
	return blocked || s.paused[scope{client, app.Category}].After(now)
}

func (s *service) deniedLocked(client string, app catalog.Entry, now time.Time) bool {
	if observeOnly() || s.nativeClient(client) {
		return false
	}
	return s.manualDeniedLocked(client, app, now) || s.quotaDeny[appKey{client, app.Name}]
}

func (s *service) blockedApps(client string) []string {
	s.mu.Lock()
	apps := s.blocks[client]
	s.mu.Unlock()
	return blockedNames(apps)
}

func blockedNames(apps map[string]catalog.Entry) []string {
	names := make([]string, 0, len(apps))
	for name := range apps {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (blocks blockSet) validate(next *index) error {
	for client, apps := range blocks {
		ip, err := netip.ParseAddr(client)
		if err != nil || !ip.Is4() || len(apps) == 0 {
			return errors.New("blocks.json 中的设备或拦截列表无效")
		}
		for name, saved := range apps {
			app, ok := next.names[name]
			if !ok || saved.Name != name || len(next.domains[name]) == 0 || saved.Category != app.Category ||
				saved.Subcategory != app.Subcategory || saved.ID != nil && app.ID != nil && *saved.ID != *app.ID {
				return errors.New("已拦截应用的分类或编号发生冲突，或不再有可执行的域名。请先核对并解除对应拦截")
			}
		}
	}
	return nil
}

// The caller holds edits while preparing and publishing the new index.
func (s *service) validateBlocks(next *index) error {
	if s.usage != nil {
		s.usage.mu.Lock()
		err := s.validateLimits(s.usage.items, next)
		s.usage.mu.Unlock()
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	blocks := s.blocks
	s.mu.Unlock()
	return blocks.validate(next)
}

func loadBlocks(next *index) (blockSet, error) {
	info, err := os.Lstat(blocksFile)
	if errors.Is(err, os.ErrNotExist) {
		return blockSet{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("blocks.json must be a regular file with permissions 0600")
	}
	f, err := os.Open(blocksFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	var blocks blockSet
	if d.Decode(&blocks) != nil || blocks == nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid blocks.json, review the local policy file")
	}
	if err := blocks.validate(next); err != nil {
		return nil, err
	}
	return blocks, nil
}

func validateStoredBlocks(next *index) error {
	_, err := loadBlocks(next)
	return err
}

func (s *service) restoreBlocks() error {
	if s.demo || s.preview {
		return nil
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	blocks, err := loadBlocks(s.index)
	if err != nil {
		return err
	}
	for client := range blocks {
		if !slices.Contains(s.cfg.Clients, client) {
			return errors.New("blocks.json contains a retired client, review the client list and saved blocks")
		}
	}
	s.mu.Lock()
	s.blocks = blocks
	s.mu.Unlock()
	return nil
}

// Compare the reviewed snapshot and publish the whole device change under
// the same writer lock as catalog updates. DNS readers never see a partial edit.
func (s *service) editBlocks(change blockChange) ([]string, error) {
	s.edits.Lock()
	defer s.edits.Unlock()
	s.mu.Lock()
	current, idx := s.blocks, s.index
	s.mu.Unlock()
	client := change.Client
	if !slices.Contains(s.cfg.Clients, client) || client == "" || s.nativeClient(client) {
		return nil, errors.New("请选择已接入的本地设备")
	}
	if change.Version != idx.version {
		return nil, errBlockVersion
	}
	if change.Expected != nil && !slices.Equal(slices.Sorted(slices.Values(change.Expected)), blockedNames(current[client])) {
		return nil, errBlocksChanged
	}
	apps := make(map[string]catalog.Entry, len(current[client])+len(change.Block))
	maps.Copy(apps, current[client])
	for _, name := range change.Block {
		app, ok := idx.names[name]
		if !ok || len(idx.domains[name]) == 0 {
			return nil, errors.New("该应用没有可执行的域名规则")
		}
		if _, exists := apps[name]; exists {
			return nil, errors.New("应用重复或已拦截，请刷新页面")
		}
		apps[name] = app
	}
	for _, name := range change.Unblock {
		if _, exists := current[client][name]; !exists {
			return nil, errors.New("应用未拦截，请刷新页面")
		}
		if _, exists := apps[name]; !exists {
			return nil, errors.New("解除列表包含重复应用，请核对选择")
		}
		delete(apps, name)
	}
	next := make(blockSet, len(current)+1)
	maps.Copy(next, current)
	if len(apps) > 0 {
		next[client] = apps
	} else {
		delete(next, client)
	}
	if !s.demo && !s.preview {
		if err := writePrivate(blocksFile, next); err != nil {
			return nil, fmt.Errorf("%w: %w", errBlockStorage, err)
		}
	}
	s.mu.Lock()
	s.blocks = next
	s.mu.Unlock()
	s.signalRefresh()
	return blockedNames(apps), nil
}
