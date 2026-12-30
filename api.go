package main

import (
	"embed"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"lansteward/internal/advisor"
	"lansteward/internal/catalog"
	"lansteward/internal/quota"
)

//go:embed web/*
var assets embed.FS

type status struct {
	// The program build is independent of the rule catalog's Version and Revision.
	GatewayRevision string `json:"gateway_revision,omitempty"`

	NativeClients []string  `json:"native_clients,omitempty"`
	LANAccess     bool      `json:"lan_access"`
	Blocked       []string  `json:"blocked"`
	Upstream      string    `json:"upstream"`
	DNS           string    `json:"dns"`
	Source        string    `json:"source"`
	Version       string    `json:"version"`
	Revision      int64     `json:"revision"`
	Preview       bool      `json:"preview"`
	Demo          bool      `json:"demo"`
	Clients       []string  `json:"clients"`
	Client        string    `json:"client"`
	Rows          []row     `json:"rows"`
	Model         bool      `json:"model"`
	Budget        int64     `json:"budget"`
	Warning       string    `json:"warning"`
	Updated       time.Time `json:"updated"`
	Total         int       `json:"total"`
	Mapped        int       `json:"mapped"`
}

type input struct {
	Version  string `json:"version"`
	Client   string `json:"client"`
	Category string `json:"category"`
	Action   string `json:"action"`
	Host     string `json:"host"`
}

func send(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Warn("response interrupted", "error_type", "write")
	}
}

func (s *service) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		send(w, versionFor(s.usageView()))
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		client := r.URL.Query().Get("client")
		if client == "" && len(s.cfg.Clients) > 0 {
			client = s.cfg.Clients[0]
		}
		if !slices.Contains(s.cfg.Clients, client) && !(client == "" && s.standby()) {
			http.Error(w, "未知设备", 400)
			return
		}
		s.mu.Lock()
		idx, warning := s.index, s.warning
		s.mu.Unlock()
		send(w, status{GatewayRevision: gatewayRevision(), NativeClients: s.nativeClients(), LANAccess: s.cfg.LANAccess, Blocked: s.blockedApps(client), Upstream: s.cfg.Upstream, DNS: s.cfg.DNS,
			Source: idx.data.Source, Version: idx.version, Revision: idx.data.Document.Revision,
			Demo: s.demo, Preview: s.preview, Clients: s.cfg.Clients, Client: client, Rows: s.summary(client, time.Now()), Model: s.model.Endpoint != "", Budget: s.cfg.Budget, Warning: warning, Updated: idx.data.Updated, Total: len(idx.data.Entries), Mapped: len(idx.domains)})
	})
	mux.HandleFunc("GET /api/catalog", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		idx := s.index
		s.mu.Unlock()
		send(w, struct {
			Version   string              `json:"version"`
			Entries   []catalog.Entry     `json:"entries"`
			Domains   map[string][]string `json:"domains"`
			Templates *templateSnapshot   `json:"ikuai,omitempty"`
		}{idx.version, idx.data.Entries, idx.domains, idx.data.Templates})
	})
	mux.HandleFunc("POST /api/blocks/batch", s.batchBlocks)
	mux.HandleFunc("GET /api/rule-scope/{id}", s.ruleScope)
	mux.HandleFunc("POST /api/rule-scope/{id}", s.ruleScope)
	mux.HandleFunc("GET /api/quotas", s.quotasHTTP)
	mux.HandleFunc("POST /api/quotas/{action}", s.quotasHTTP)
	mux.HandleFunc("GET /api/updates", func(w http.ResponseWriter, r *http.Request) { send(w, s.updates()) })
	mux.HandleFunc("POST /api/updates/{action}", s.updateAPI)
	mux.HandleFunc("POST /api/{method}", s.mutate)
	mux.HandleFunc("GET /api/reviews", func(w http.ResponseWriter, r *http.Request) { send(w, s.listReviews(time.Now())) })
	mux.HandleFunc("POST /api/reviews/{action}", s.reviewAPI)
	mux.HandleFunc("GET /api/domain-blocks", s.domainBlocksHTTP)
	mux.HandleFunc("POST /api/domain-blocks/{action}", s.domainBlocksHTTP)
	for path, asset := range map[string]string{"/{$}": "index.html", "/style.css": "style.css", "/app.js": "app.js"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, assets, "web/"+asset) })
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !s.panel.accepts(r) {
			http.Error(w, "本地管理地址不匹配", 403)
			return
		}
		if healthProbe(r) {
			if q := s.usage; q != nil && q.socket != nil {
				q.mu.Lock()
				elapsed := time.Now().Unix() - q.last
				ok := q.good && elapsed >= 0 && elapsed <= quota.MaxSampleAge && q.err == ""
				q.mu.Unlock()
				if !ok {
					http.Error(w, "sampler not ready", 503)
					return
				}
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			if _, err := io.WriteString(w, "ok"); err != nil {
				slog.Warn("health response interrupted", "error_type", "write")
			}
			return
		}
		if r.Method == "POST" && (r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-LAN-Steward") != "1") {
			http.Error(w, "请从本地控制台发起操作", 403)
			return
		}
		if observeOnly() && r.Method == http.MethodPost {
			switch r.URL.Path {
			case "/api/quotas/save", "/api/quotas/delete", "/api/check":
			default:
				http.Error(w, "当前仅观察计时，已禁用限制操作", http.StatusForbidden)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *service) mutate(w http.ResponseWriter, r *http.Request) {
	var body input
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || !slices.Contains(s.cfg.Clients, body.Client) {
		http.Error(w, "无效的设备或请求", 400)
		return
	}
	if s.nativeClient(body.Client) {
		http.Error(w, "该设备由爱快管理，请在配额中操作", 409)
		return
	}
	switch r.PathValue("method") {
	case "policy":
		if err := s.change(scope{body.Client, body.Category}, body.Action, body.Version, time.Now()); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		send(w, struct{}{})
	case "check":
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(body.Host)), ".")
		if !validHost(host) {
			http.Error(w, "请填写完整域名，无需网址前缀", 400)
			return
		}
		s.mu.Lock()
		app := s.index.match(host)
		refused := s.deniedLocked(body.Client, app, time.Now())
		_, blocked := s.blocks[body.Client][app.Name]
		blocked = blocked || s.quotaDeny[appKey{body.Client, app.Name}]
		s.mu.Unlock()
		send(w, struct {
			App     catalog.Entry `json:"app"`
			Refused bool          `json:"refused"`
			Blocked bool          `json:"blocked"`
		}{app, refused, blocked})
	case "advise":
		if s.model.Endpoint == "" {
			http.Error(w, "请配置 AI_ENDPOINT 和 AI_MODEL 后重启", 409)
			return
		}
		inputFacts := facts(s.summary(body.Client, time.Now()), s.cfg.Budget)
		if len(inputFacts) == 0 {
			http.Error(w, "今天尚无已分类的 DNS 请求", 409)
			return
		}
		a, err := advisor.Recommend(r.Context(), s.model, inputFacts)
		if err != nil {
			slog.Error("AI request failed", "error", err)
			http.Error(w, "模型请求或建议校验失败，请查看服务日志", 502)
			return
		}
		for _, f := range inputFacts {
			if f.ID == a.ID {
				send(w, struct {
					Category string         `json:"category"`
					Advice   advisor.Advice `json:"advice"`
				}{f.Category, a})
				return
			}
		}
		http.Error(w, "模型返回无效分类", 502)
	default:
		http.NotFound(w, r)
	}
}
