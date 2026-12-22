package main

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
)

type blockChange struct {
	Client   string   `json:"client"`
	Version  string   `json:"version"`
	Expected []string `json:"expected"`
	Block    []string `json:"block"`
	Unblock  []string `json:"unblock"`
}

var (
	errBlockVersion  = errors.New("域名规则已更新，请重新审阅拦截范围")
	errBlocksChanged = errors.New("这台设备的手动拦截列表已变化，请刷新后重新核对")
	errBlockStorage  = errors.New("无法保存手动拦截列表，请检查网关存储权限和可用空间")
)

func (s *service) batchBlocks(w http.ResponseWriter, r *http.Request) {
	var change blockChange
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
	d.DisallowUnknownFields()
	err := d.Decode(&change)
	if err == nil {
		err = d.Decode(new(any))
	}
	var size *http.MaxBytesError
	switch {
	case observeOnly():
		http.Error(w, "仅观察模式不支持手动拦截", http.StatusForbidden)
		return
	case errors.As(err, &size):
		http.Error(w, "请求过大，请减少本次修改的应用数", http.StatusRequestEntityTooLarge)
		return
	case !errors.Is(err, io.EOF) || change.Expected == nil || change.Version == "" || len(change.Block)+len(change.Unblock) == 0:
		http.Error(w, "请提供设备、规则版本、原有拦截列表和本次修改项", http.StatusBadRequest)
		return
	case !slices.Contains(s.cfg.Clients, change.Client):
		http.Error(w, "请选择已接入的设备", http.StatusBadRequest)
		return
	case s.nativeClient(change.Client):
		http.Error(w, "该设备由爱快管理，请使用爱快规则编辑", http.StatusConflict)
		return
	}
	next, err := s.editBlocks(change)
	switch {
	case errors.Is(err, errBlockStorage):
		slog.Error("application block commit failed", "status", http.StatusInternalServerError, "operation", "batch")
		http.Error(w, errBlockStorage.Error(), http.StatusInternalServerError)
	case errors.Is(err, errBlockVersion), errors.Is(err, errBlocksChanged):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		send(w, struct {
			Blocked []string `json:"blocked"`
		}{next})
	}
}
