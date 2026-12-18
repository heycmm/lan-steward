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

func (s *service) deniedLocked(client string, app catalog.Entry, now time.Time) bool {
	if observeOnly() || s.nativeClient(client) {
		return false
	}
	_, blocked := s.blocks[client][app.Name]
	return blocked || s.quotaDeny[appKey{client, app.Name}] || s.paused[scope{client, app.Category}].After(now)
}

func (s *service) blockedApps(client string) []string {
	s.mu.Lock()
	apps := s.blocks[client]
	s.mu.Unlock()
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

func (s *service) keepBlock(client, name, action, version string) error {
	if !slices.Contains(s.cfg.Clients, client) || name == "" {
		return errors.New("请选择已接入的设备和完整应用名")
	}
	s.edits.Lock()
	defer s.edits.Unlock()
	s.mu.Lock()
	current, idx := s.blocks, s.index
	s.mu.Unlock()
	apps := make(map[string]catalog.Entry, len(current[client])+1)
	maps.Copy(apps, current[client])
	_, exists := apps[name]
	switch action {
	case "block":
		if version != idx.version {
			return errors.New("域名规则已更新，请重新审阅拦截范围")
		}
		app, ok := idx.names[name]
		if !ok || len(idx.domains[name]) == 0 {
			return errors.New("该应用没有可执行的域名规则")
		}
		if exists {
			return errors.New("应用已拦截，请刷新页面")
		}
		apps[name] = app
	case "unblock":
		if !exists {
			return errors.New("应用未拦截，请刷新页面")
		}
		delete(apps, name)
	default:
		return errors.New("不支持的拦截动作")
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
			return fmt.Errorf("persist application blocks: %w", err)
		}
	}
	s.mu.Lock()
	s.blocks = next
	s.mu.Unlock()
	return nil
}
