package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const apkName = "lan-steward.apk"

type consoleConfig struct {
	origin, cidr, user, vpnIP, relayPort string
	site, downloads, sessions, socket    string
	stableDir, stableSigner              string
	hash                                 []byte
}

type consoleServer struct {
	cfg           consoleConfig
	host          string
	useTLS        bool
	network       netip.Prefix
	vpn           netip.Addr
	store         *sessions
	files         localFiles
	limiter       throttle
	transport     *http.Transport
	ruleTransport *http.Transport
}

// Check the entire management prefix. A private first address alone may
// belong to a larger network that also includes publicly routed addresses.
func lanPrefix(network netip.Prefix) bool {
	for _, block := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "fc00::/7", "::1/128"} {
		allowed := netip.MustParsePrefix(block)
		if allowed.Contains(network.Addr()) && allowed.Bits() <= network.Bits() {
			return true
		}
	}
	return false
}

func newConsole(cfg consoleConfig) (*consoleServer, error) {
	if err := validateStableConfig(cfg.stableDir, cfg.stableSigner); err != nil {
		return nil, err
	}
	u, err := url.Parse(cfg.origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || cfg.origin != u.Scheme+"://"+u.Host {
		return nil, errors.New("STEWARD_ORIGIN requires an HTTP or HTTPS origin without a path")
	}
	if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
		return nil, errors.New("STEWARD_ORIGIN requires a valid explicit port")
	}
	if cfg.relayPort == "" {
		cfg.relayPort = "8788"
	}
	if port, err := strconv.Atoi(cfg.relayPort); err != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != cfg.relayPort {
		return nil, errors.New("STEWARD_CONSOLE_PORT must be a decimal port from 1024 to 65535")
	}
	cidr, err := netip.ParsePrefix(cfg.cidr)
	if err != nil || cidr.Bits() == 0 {
		return nil, errors.New("STEWARD_ADMIN_CIDR requires an explicit management network")
	}
	var vpn netip.Addr
	if cfg.vpnIP != "" {
		vpn, err = netip.ParseAddr(cfg.vpnIP)
		if err != nil || !vpn.Is4() || !vpn.IsPrivate() {
			return nil, errors.New("STEWARD_ADMIN_VPN_IP requires one private IPv4 peer address")
		}
	}
	if cfg.user == "" || strings.TrimSpace(cfg.user) != cfg.user {
		return nil, errors.New("set STEWARD_ADMIN_USER")
	}
	if _, err := bcrypt.Cost(cfg.hash); err != nil {
		return nil, errors.New("invalid bcrypt password file")
	}
	dir := cfg.sessions
	if u.Scheme == "http" {
		addr, err := netip.ParseAddr(u.Hostname())
		if err != nil || !lanPrefix(netip.PrefixFrom(addr, addr.BitLen())) || !lanPrefix(cidr) {
			return nil, errors.New("HTTP requires a private or loopback IP and management subnet")
		}
		// Keep old HTTPS sessions isolated during upgrades and rollbacks.
		dir = path.Join(dir, "http-"+u.Port())
	}
	store, err := openSessions(dir, cfg.user, cfg.hash)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "http" {
		store.cookie.Name = "lan-steward-http-" + u.Port()
		store.cookie.Secure = false
	}
	return &consoleServer{
		cfg: cfg, host: u.Host, useTLS: u.Scheme == "https", network: cidr, vpn: vpn, store: store, transport: gatewayTransport(cfg.socket),
		ruleTransport: gatewayTransport(cfg.socket + ".rules"),
		files:         localFiles{inventory: "/inventory", logs: "/logs", sessions: cfg.sessions},
	}, nil
}

// Separate transports prevent an idle connection for one Unix socket from
// satisfying a request for the other, despite their common loopback Host.
func gatewayTransport(socket string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: 3 * time.Second}
			return dialer.DialContext(ctx, "unix", socket)
		},
		DisableCompression: true, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 40 * time.Second,
	}
}

func ruleEndpoint(p string) bool {
	id, ok := strings.CutPrefix(p, "/api/rule-scope/")
	return ok && id != "" && !strings.Contains(id, "/")
}

type sessionView struct {
	Authenticated bool   `json:"authenticated"`
	Username      string `json:"username"`
	Expires       int64  `json:"expires"`
	Download      bool   `json:"download"`
}

func authJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Warn("console response interrupted")
	}
}

func reject(w http.ResponseWriter, status int, message string) {
	authJSON(w, status, map[string]string{"error": message})
}

func (s *consoleServer) session(w http.ResponseWriter, expiry int64) {
	view := sessionView{Expires: expiry, Authenticated: expiry > 0}
	if view.Authenticated {
		view.Username = s.cfg.user
	}
	info, err := os.Lstat(path.Join(s.cfg.downloads, apkName))
	view.Download = s.cfg.stableDir != "" || (err == nil && info.Mode().IsRegular())
	authJSON(w, http.StatusOK, view)
}

func (s *consoleServer) login(w http.ResponseWriter, ip netip.Addr, old string, body []byte) {
	var form struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Remember bool   `json:"remember"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&form) != nil || decoder.Decode(new(any)) != io.EOF || form.Username == "" || len(form.Password) == 0 || len(form.Password) > 72 {
		reject(w, 400, "请填写有效的账号和密码")
		return
	}
	if !s.limiter.acquire(ip, time.Now()) {
		w.Header().Set("Retry-After", "60")
		reject(w, 429, "登录请求过多，请稍后重试")
		return
	}
	defer s.limiter.release()
	match := subtle.ConstantTimeCompare([]byte(form.Username), []byte(s.cfg.user))
	if err := bcrypt.CompareHashAndPassword(s.cfg.hash, []byte(form.Password)); err != nil || match != 1 {
		reject(w, 401, "账号或密码错误")
		return
	}
	cookie, expiry, err := s.store.issue(old, form.Remember, time.Now())
	if err != nil {
		reject(w, 503, "无法保存登录状态")
		return
	}
	http.SetCookie(w, cookie)
	s.session(w, expiry)
}

// Match the socket peer only, never a forwarded header or an app identifier.
func (s *consoleServer) permitted(ip netip.Addr) bool {
	return s.network.Contains(ip) || s.vpn.IsValid() && s.vpn == ip
}

// Use fixed categories only. No URLs, peer addresses, headers or credentials
// enter logs, even on malformed requests.
func forbidden(w http.ResponseWriter, r *http.Request, reason, message string) {
	area := "other"
	switch {
	case publicPage(r.URL.Path):
		area = "page"
	case strings.HasPrefix(r.URL.Path, "/auth/"):
		area = "auth"
	case strings.HasPrefix(r.URL.Path, "/downloads/"):
		area = "download"
	case strings.HasPrefix(r.URL.Path, "/api/"), strings.HasPrefix(r.URL.Path, "/admin/"):
		area = "management"
	}
	slog.Warn("console request rejected", "status", http.StatusForbidden, "reason", reason, "area", area)
	reject(w, http.StatusForbidden, message)
}

func (s *consoleServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	p := r.URL.Path
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if (r.TLS != nil) != s.useTLS || err != nil || r.URL.IsAbs() || r.URL.RawPath != "" || path.Clean(p) != p || strings.Contains(p, "\\") {
		forbidden(w, r, "request", "请求不可用")
		return
	}
	ip := remote.Addr().Unmap()
	post := r.Method == http.MethodPost
	origins := r.Header.Values("Origin")
	public := (r.Method == http.MethodGet || r.Method == http.MethodHead) && publicPage(p)
	if len(origins) > 1 || len(origins) == 1 && origins[0] != s.cfg.origin || post && len(origins) == 0 ||
		!public && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		forbidden(w, r, "origin", "请求来源不匹配")
		return
	}
	if r.Method == http.MethodGet && p == "/healthz" && (ip.IsLoopback() || s.permitted(ip) && r.Host == s.host) {
		w.Header().Set("Content-Type", "text/plain")
		if _, err := io.WriteString(w, "ok\n"); err != nil {
			slog.Warn("health response interrupted")
		}
		return
	}
	if r.Host != s.host {
		forbidden(w, r, "host", "请使用指定的管理地址")
		return
	}
	if !s.permitted(ip) {
		forbidden(w, r, "network", "请连接家庭 Wi-Fi 或已授权的家庭 VPN")
		return
	}
	var body []byte
	if post {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 || len(r.Header.Values("X-LAN-Steward")) != 1 || r.Header.Get("X-LAN-Steward") != "1" || r.Header.Get("Content-Encoding") != "" {
			forbidden(w, r, "submit", "请从本地管理页提交请求")
			return
		}
		limit := int64(64 << 10)
		if ruleEndpoint(p) || p == "/api/blocks/batch" {
			limit = 256 << 10
		}
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			reject(w, 413, "请求过大或读取失败")
			return
		}
		if !json.Valid(body) && !(p == "/auth/logout" && len(body) == 0) {
			reject(w, 400, "请提交 JSON 数据")
			return
		}
	} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
		reject(w, 405, "不支持的请求方法")
		return
	}
	if public {
		if p == "/" {
			p = "/index.html"
		}
		serveAsset(w, r, s.cfg.site, p[1:])
		return
	}
	token := ""
	if cookies := r.CookiesNamed(s.store.cookie.Name); len(cookies) == 1 {
		token = cookies[0].Value
	}
	switch {
	case post && p == "/auth/login":
		s.login(w, ip, token, body)
		return
	case post && p == "/auth/logout":
		if err := s.store.revoke(token); err != nil {
			reject(w, 503, "未能撤销登录状态")
			return
		}
		cookie := s.store.cookie
		cookie.MaxAge = -1
		http.SetCookie(w, &cookie)
		s.session(w, 0)
		return
	}
	expiry := s.store.expiry(token, time.Now().Unix())
	if r.Method == http.MethodGet && p == "/auth/session" {
		s.session(w, expiry)
		return
	}
	if expiry == 0 {
		reject(w, 401, "请先登录")
		return
	}
	switch {
	case r.Method == http.MethodGet && p == "/api/version":
		s.version(w, r)
	case !post && (p == "/admin/android" || p == "/downloads/"+apkName || p == "/downloads/ikuai-nexus.apk"):
		s.android(w, r)
	case r.Method == http.MethodGet && (p == "/admin/devices" || p == "/admin/logs" || p == "/admin/catalog") || post && p == "/admin/devices/rename":
		s.files.localAdmin(w, s.internalRequest(r, body))
	case (post || r.Method == http.MethodGet) && ruleEndpoint(p):
		proxy(w, s.internalRequest(r, body), s.ruleTransport)
	case p == "/api/rule-scope" || strings.HasPrefix(p, "/api/rule-scope/"):
		reject(w, 404, "未找到规则")
	case strings.HasPrefix(p, "/api/") && (post || r.Method == http.MethodGet):
		proxy(w, s.internalRequest(r, body), s.transport)
	default:
		reject(w, 404, "未找到资源")
	}
}

func publicPage(p string) bool {
	if p == "/" || p == "/index.html" || p == "/app-icon.svg" || p == "/manifest.webmanifest" {
		return true
	}
	return strings.HasPrefix(p, "/assets/") && !strings.Contains(p, "/.") && !strings.HasSuffix(p, ".map")
}

func serveAsset(w http.ResponseWriter, r *http.Request, dir, name string) {
	f, err := os.OpenInRoot(dir, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// Rebuild requests instead of copying cookies, authorization, forwarded headers,
// trailers or the external host into the trusted application.
func (s *consoleServer) internalRequest(r *http.Request, body []byte) *http.Request {
	target := &url.URL{Scheme: "http", Host: "127.0.0.1:" + s.cfg.relayPort, Path: r.URL.Path}
	if strings.HasPrefix(target.Path, "/admin/") {
		target.RawQuery = r.URL.Query().Encode()
	} else if target.Path == "/api/state" || target.Path == "/api/domain-blocks" {
		if client := r.URL.Query().Get("client"); client != "" {
			target.RawQuery = url.Values{"client": {client}}.Encode()
		}
	}
	req := (&http.Request{Method: r.Method, Host: target.Host, URL: target, Header: make(http.Header), Body: http.NoBody}).WithContext(r.Context())
	req.Header.Set("Origin", "http://"+target.Host)
	req.Header.Set("User-Agent", "")
	if r.Method == http.MethodPost {
		req.Header.Set("X-LAN-Steward", "1")
		req.Header.Set("Content-Type", "application/json")
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
	}
	return req
}

func proxy(w http.ResponseWriter, req *http.Request, transport *http.Transport) {
	res, err := transport.RoundTrip(req)
	if err != nil {
		reject(w, 502, "网关服务暂不可用")
		return
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 && res.StatusCode < 400 {
		reject(w, 502, "网关响应无效")
		return
	}
	contentType := "text/plain; charset=utf-8"
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		contentType = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(res.StatusCode)
	if _, err := io.Copy(w, res.Body); err != nil {
		slog.Warn("gateway response interrupted")
	}
}
