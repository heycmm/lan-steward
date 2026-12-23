package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"lansteward/internal/ikuai"
)

const domainBlocksFile = ".state/domain-blocks.json"

// A managed domain block is a single iKuai ACL drop rule scoped to one
// iKuai-bound client. The gateway owns the router rule ID and exposes it for
// add/delete from the authenticated console and Android app.
type domainBlock struct {
	ID      string   `json:"id"`
	Client  string   `json:"client"`
	Domain  string   `json:"domain"`
	IPs     []string `json:"ips"`
	RuleID  int      `json:"rule_id"`
	Created int64    `json:"created"`
}

type domainBlockFile struct {
	Blocks []domainBlock `json:"blocks"`
}

type domainBlockError struct {
	status  int
	message string
}

func (e *domainBlockError) Error() string { return e.message }

func domainBlockErr(status int, message string) error {
	return &domainBlockError{status: status, message: message}
}

var (
	domainResolver = func(ctx context.Context, host string) ([]string, error) {
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]bool, len(ips))
		out := make([]string, 0, len(ips))
		for _, raw := range ips {
			ip, ok := netip.AddrFromSlice(raw)
			if !ok || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			text := ip.String()
			if !seen[text] {
				seen[text] = true
				out = append(out, text)
			}
		}
		slices.Sort(out)
		if len(out) == 0 {
			return nil, errors.New("no public IPv4 addresses")
		}
		if len(out) > 16 {
			out = out[:16]
		}
		return out, nil
	}
	domainACLCreate = ikuai.CreateDomainACL
	domainACLDelete = ikuai.DeleteDomainACL
)

func validDomainBlockHost(host string) bool {
	if len(host) < 3 || len(host) > 253 || strings.TrimSpace(host) != host || strings.ToLower(host) != host {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	if strings.ContainsAny(host, " *~/:\\") {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func (s *service) loadDomainBlocks() error {
	info, err := os.Lstat(domainBlocksFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return errors.New("domain-blocks.json must be a regular file with permissions 0600")
	}
	raw, err := os.ReadFile(domainBlocksFile)
	if err != nil {
		return err
	}
	var file domainBlockFile
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&file) != nil || decoder.Decode(new(any)) != io.EOF || file.Blocks == nil {
		return errors.New("invalid domain-blocks.json")
	}
	seenID, seenPair, seenRule := map[string]bool{}, map[string]bool{}, map[int]bool{}
	for _, b := range file.Blocks {
		pair := b.Client + "\x00" + b.Domain
		if b.ID == "" || seenID[b.ID] || seenPair[pair] || b.RuleID <= 0 || seenRule[b.RuleID] ||
			!s.nativeClient(b.Client) || !validDomainBlockHost(b.Domain) || len(b.IPs) == 0 || len(b.IPs) > 16 {
			return errors.New("invalid domain-blocks.json entry")
		}
		for _, ip := range b.IPs {
			parsed, err := netip.ParseAddr(ip)
			if err != nil || !parsed.Is4() || parsed.String() != ip {
				return errors.New("invalid domain-blocks.json address")
			}
		}
		seenID[b.ID], seenPair[pair], seenRule[b.RuleID] = true, true, true
	}
	s.domainBlocks = file.Blocks
	return nil
}

func (s *service) domainBlockList(client string) []domainBlock {
	s.domainMu.Lock()
	defer s.domainMu.Unlock()
	return s.domainBlockListLocked(client)
}

func (s *service) domainBlockListLocked(client string) []domainBlock {
	out := make([]domainBlock, 0, len(s.domainBlocks))
	for _, b := range s.domainBlocks {
		if client != "" && b.Client != client {
			continue
		}
		copyBlock := b
		copyBlock.IPs = slices.Clone(b.IPs)
		out = append(out, copyBlock)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Client != out[j].Client {
			return out[i].Client < out[j].Client
		}
		if out[i].Domain != out[j].Domain {
			return out[i].Domain < out[j].Domain
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func newDomainTag() (string, error) {
	var seed [4]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return "", err
	}
	return "ls-" + hex.EncodeToString(seed[:]), nil
}

func (s *service) addDomainBlock(ctx context.Context, client, domain string) ([]domainBlock, error) {
	client = strings.TrimSpace(client)
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if !validDomainBlockHost(domain) {
		return nil, domainBlockErr(http.StatusBadRequest, "请输入完整的小写域名，不要包含协议、路径或通配符")
	}
	if !validACLClientIP(client) || !s.nativeClient(client) {
		return nil, domainBlockErr(http.StatusBadRequest, "域名阻断仅支持已绑定爱快的受管设备")
	}
	if s.router == nil {
		return nil, domainBlockErr(http.StatusConflict, "当前实例未连接爱快路由器")
	}
	if observeOnly() || standalone() {
		return nil, domainBlockErr(http.StatusForbidden, "当前模式不允许新增阻断规则")
	}
	s.domainMu.Lock()
	for _, b := range s.domainBlocks {
		if b.Client == client && b.Domain == domain {
			s.domainMu.Unlock()
			return nil, domainBlockErr(http.StatusConflict, "该设备已存在相同域名规则")
		}
	}
	s.domainMu.Unlock()

	resolveCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ips, err := domainResolver(resolveCtx, domain)
	cancel()
	if err != nil || len(ips) == 0 {
		return nil, domainBlockErr(http.StatusBadGateway, "无法解析该域名的公网 IPv4，请检查域名或稍后重试")
	}
	if !validACLClientIP(client) || !validDomainBlockHost(domain) || len(ips) > 16 {
		return nil, domainBlockErr(http.StatusBadRequest, "域名解析结果无效")
	}

	s.domainMu.Lock()
	defer s.domainMu.Unlock()
	for _, b := range s.domainBlocks {
		if b.Client == client && b.Domain == domain {
			return nil, domainBlockErr(http.StatusConflict, "该设备已存在相同域名规则")
		}
	}
	tag, err := newDomainTag()
	if err != nil {
		return nil, domainBlockErr(http.StatusInternalServerError, "无法生成本地规则编号")
	}
	ruleID, err := domainACLCreate(ctx, s.router.cfg, tag, client, ips)
	if err != nil {
		return nil, domainBlockErr(http.StatusBadGateway, "爱快域名阻断规则创建或回读失败，未保存")
	}
	block := domainBlock{
		ID:      newBlockID(),
		Client:  client,
		Domain:  domain,
		IPs:     ips,
		RuleID:  ruleID,
		Created: time.Now().Unix(),
	}
	next := append(slices.Clone(s.domainBlocks), block)
	if err := writePrivate(domainBlocksFile, domainBlockFile{Blocks: next}); err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = domainACLDelete(cleanup, s.router.cfg, ruleID)
		cancel()
		return nil, domainBlockErr(http.StatusInternalServerError, "保存域名阻断记录失败，已撤销爱快规则")
	}
	s.domainBlocks = next
	return s.domainBlockListLocked(client), nil
}

func (s *service) deleteDomainBlock(ctx context.Context, id string) ([]domainBlock, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, domainBlockErr(http.StatusBadRequest, "缺少规则编号")
	}
	if observeOnly() || standalone() {
		return nil, domainBlockErr(http.StatusForbidden, "当前模式不允许删除阻断规则")
	}
	s.domainMu.Lock()
	defer s.domainMu.Unlock()
	index := slices.IndexFunc(s.domainBlocks, func(b domainBlock) bool { return b.ID == id })
	if index < 0 {
		return nil, domainBlockErr(http.StatusNotFound, "未找到该域名规则，请刷新后重试")
	}
	block := s.domainBlocks[index]
	if s.router != nil && block.RuleID > 0 {
		if err := domainACLDelete(ctx, s.router.cfg, block.RuleID); err != nil {
			return nil, domainBlockErr(http.StatusBadGateway, "删除爱快域名阻断规则失败，请检查路由器后重试")
		}
	}
	next := slices.Delete(slices.Clone(s.domainBlocks), index, index+1)
	if err := writePrivate(domainBlocksFile, domainBlockFile{Blocks: next}); err != nil {
		return nil, domainBlockErr(http.StatusInternalServerError, "爱快规则已删除，但本地记录保存失败，请重试删除")
	}
	s.domainBlocks = next
	return s.domainBlockListLocked(""), nil
}

func validACLClientIP(client string) bool {
	ip, err := netip.ParseAddr(client)
	return err == nil && ip.Is4() && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast()
}

func newBlockID() string {
	return rand.Text()
}

type domainBlockView struct {
	Supported bool          `json:"supported"`
	Blocks    []domainBlock `json:"blocks"`
}

func (s *service) domainBlocksView(client string) domainBlockView {
	return domainBlockView{
		Supported: s.router != nil && len(s.native) > 0,
		Blocks:    s.domainBlockList(client),
	}
}

func writeDomainBlockError(w http.ResponseWriter, err error) {
	var target *domainBlockError
	if errors.As(err, &target) {
		http.Error(w, target.message, target.status)
		return
	}
	http.Error(w, "域名阻断操作失败，请稍后重试", http.StatusBadGateway)
}

func (s *service) domainBlocksHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		send(w, s.domainBlocksView(strings.TrimSpace(r.URL.Query().Get("client"))))
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "不支持的请求方法", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		Client string `json:"client"`
		Domain string `json:"domain"`
		ID     string `json:"id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&payload) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "请求格式不正确", http.StatusBadRequest)
		return
	}
	switch r.PathValue("action") {
	case "add":
		blocks, err := s.addDomainBlock(r.Context(), payload.Client, payload.Domain)
		if err != nil {
			writeDomainBlockError(w, err)
			return
		}
		send(w, domainBlockView{Supported: true, Blocks: blocks})
	case "delete":
		blocks, err := s.deleteDomainBlock(r.Context(), payload.ID)
		if err != nil {
			writeDomainBlockError(w, err)
			return
		}
		send(w, domainBlockView{Supported: true, Blocks: blocks})
	default:
		http.NotFound(w, r)
	}
}
