package main

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"
)

func (s *service) reviewAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key string `json:"key"`
	}
	action := r.PathValue("action")
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || (action == "load") != (in.Key == "") {
		http.Error(w, "审阅参数无效", 400)
		return
	}
	switch action {
	case "load":
		if !s.loading.TryLock() {
			http.Error(w, "正在获取候选，请稍后重试", 409)
			return
		}
		defer s.loading.Unlock()
		if err := s.refreshReviews(r); err != nil {
			slog.Warn("candidate refresh failed", "source", s.source(), "error", err)
			if s.source() == "file" {
				http.Error(w, "没有可用的本地候选。请在本机执行 candidates 生成最近 24 小时内的快照。", 409)
				return
			}
			http.Error(w, "获取候选失败，请检查爱快只读接口和服务日志", 502)
			return
		}
	case "approve", "revoke":
		if err := s.applyReview(action, in.Key, time.Now()); err != nil {
			if errors.Is(err, errStale) || errors.Is(err, errPaused) {
				http.Error(w, err.Error(), 409)
				return
			}
			slog.Error("review transaction failed", "operation", action, "error", err)
			http.Error(w, "保存失败，原有规则未变。请检查存储权限和目录一致性。", 500)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	send(w, s.listReviews(time.Now()))
}
