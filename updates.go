package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"lansteward/internal/publisher"
	"lansteward/internal/scheduler"
)

const scheduleFile = ".state/updates.json"

type jobStatus struct {
	scheduler.Job
	Ready  bool   `json:"ready"`
	Reason string `json:"reason"`
}

type updateStatus struct {
	Standalone bool        `json:"standalone,omitempty"`
	Managed    bool        `json:"managed"`
	Source     string      `json:"source"`
	Revision   int64       `json:"revision"`
	Updated    string      `json:"updated"`
	Jobs       []jobStatus `json:"jobs"`
}

// Only the container control plane owns the scheduler. Neither demo nor
// native preview mode can start timers or publish via management endpoints.
func (s *service) openUpdates() error {
	_, err := os.Stat(scheduleFile)
	first := errors.Is(err, os.ErrNotExist)
	if !first && err != nil {
		return err
	}
	tasks, err := scheduler.Open(scheduleFile, s.runUpdate)
	if err != nil {
		return err
	}
	s.tasks = tasks
	if first && s.index.data.Updated.IsZero() {
		return tasks.Trigger("subscribe")
	}
	return nil
}

func readiness(id string) string {
	switch id {
	case "subscribe":
		return ""
	case "collect":
		cfg, err := sourceConfig()
		if err != nil {
			return "请检查爱快只读采集的凭据文件和权限。"
		}
		base, err := url.Parse(cfg.BaseURL)
		if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || cfg.Token == "" {
			return "仅维护端需要。请配置爱快地址和只读凭据文件。"
		}
		return ""
	case "publish":
		if err := publisher.Ready(); err != nil {
			return "仅维护者可用。请检查 publisher-secrets 中的 github_token、signing_seed、文件权限和公钥匹配。"
		}
		return ""
	default:
		return "未知任务"
	}
}

func (s *service) updates() updateStatus {
	s.mu.Lock()
	data := s.index.data
	s.mu.Unlock()
	out := updateStatus{Managed: s.tasks != nil, Source: data.Source, Revision: data.Document.Revision, Jobs: []jobStatus{}}
	if !data.Updated.IsZero() {
		out.Updated = data.Updated.Format(time.RFC3339)
	}
	if standalone() {
		out.Standalone = true
		return out
	}
	if s.tasks == nil {
		for _, j := range scheduler.DefaultJobs() {
			out.Jobs = append(out.Jobs, jobStatus{Job: j, Reason: "仅 Docker 实例可设置"})
		}
		return out
	}
	for _, j := range s.tasks.Jobs() {
		reason := readiness(j.ID)
		out.Jobs = append(out.Jobs, jobStatus{Job: j, Ready: reason == "", Reason: reason})
	}
	return out
}

func (s *service) updateAPI(w http.ResponseWriter, r *http.Request) {
	if standalone() {
		http.Error(w, "独立网关已关闭外部更新、采集和发布", http.StatusForbidden)
		return
	}
	if s.tasks == nil {
		http.Error(w, "请在 Docker 审阅或旁路模式中管理定时任务", http.StatusForbidden)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	decoder.DisallowUnknownFields()
	switch r.PathValue("action") {
	case "settings":
		var in struct {
			ID      string `json:"id"`
			Enabled *bool  `json:"enabled"`
			Time    string `json:"time"`
		}
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF || in.Enabled == nil {
			http.Error(w, "请提供任务、开关和时间", 400)
			return
		}
		if reason := readiness(in.ID); *in.Enabled && reason != "" {
			http.Error(w, reason, 409)
			return
		}
		if err := s.tasks.Configure(in.ID, *in.Enabled, in.Time); err != nil {
			slog.Warn("update settings rejected", "error", err)
			http.Error(w, "设置未保存，请检查任务、时间、运行状态和数据卷", 409)
			return
		}
	case "run":
		var in struct {
			ID string `json:"id"`
		}
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "只需指定任务", 400)
			return
		}
		if reason := readiness(in.ID); reason != "" {
			http.Error(w, reason, 409)
			return
		}
		if err := s.tasks.Trigger(in.ID); err != nil {
			slog.Warn("job not started", "error", err)
			http.Error(w, "任务未启动，请检查是否已有任务在运行", 409)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	send(w, s.updates())
}

func (s *service) runUpdate(ctx context.Context, id string) (string, error) {
	if reason := readiness(id); reason != "" {
		return "", errors.New(reason)
	}
	switch id {
	case "subscribe":
		data, err := fetchCatalog(ctx)
		if err == nil {
			err = s.installUpdate(data)
		}
		if err != nil {
			slog.Error("signed subscription failed", "error", err)
			return "", errors.New("订阅更新失败，已保留当前规则，请检查网络、签名、策略冲突及容器日志")
		}
		return fmt.Sprintf("已验签并载入版本 %d，共 %d 个应用", data.Document.Revision, len(data.Document.Rules)), nil
	case "collect":
		batch, err := fetchPrivate(ctx)
		if err != nil {
			slog.Error("private label collection failed", "error", err)
			return "", errors.New("爱快采集失败，请检查 API 权限、TLS 证书和网络连接")
		}
		current, err := storedSnapshot()
		if err == nil {
			current = mergeLocal(current, batch.local)
		}
		if err == nil {
			err = s.reloadPrivate(current, batch)
		}
		if err != nil {
			slog.Error("private labels retained for inspection", "error", err)
			return "", errors.New("采集完成但新分类与本地策略不兼容，运行中的规则保持不变")
		}
		return fmt.Sprintf("爱快目录 %d 项，已识别 %d 个应用 ID，%d 个域名候选。新域名需审核。", len(batch.local.Entries), batch.ids, len(batch.candidates)), nil
	case "publish":
		revision, err := publisher.Publish(ctx)
		if err != nil {
			slog.Error("public rule publication failed", "error", err)
			return "", errors.New("公开规则发布失败，请检查 GitHub 权限、签名、上游数据和容器日志")
		}
		return fmt.Sprintf("GitHub 已核对版本 %d", revision), nil
	}
	return "", errors.New("未知任务")
}

func (s *service) installUpdate(data *snapshot) error {
	s.edits.Lock()
	defer s.edits.Unlock()
	if err := trusted(data.Document, &s.index.data.Document); err != nil {
		return err
	}
	idx, err := withReviews(*data, s.cfg.Hosts, s.index.reviewed)
	if err != nil {
		return err
	}
	if err := s.validateBlocks(idx); err != nil {
		return err
	}
	next, err := publish(&idx.data, s.cfg.Hosts, s.index.reviewed)
	if err != nil {
		return err
	}
	s.swapIndex(next)
	return nil
}

func (s *service) reloadPrivate(current snapshot, collected collection) error {
	s.edits.Lock()
	defer s.edits.Unlock()
	if err := trusted(current.Document, &s.index.data.Document); err != nil {
		return err
	}
	idx, err := withReviews(current, s.cfg.Hosts, s.index.reviewed)
	if err != nil {
		return err
	}
	if err := s.validateBlocks(idx); err != nil {
		return err
	}
	if err := validateStoredBlocks(idx); err != nil {
		return err
	}
	if err := collected.store(); err != nil {
		return err
	}
	s.swapIndex(idx)
	s.stageLocked(collected.candidates, time.Now())
	return nil
}

func (s *service) swapIndex(next *index) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index = next
	s.queue = batch{}
	s.warning = ""
}
