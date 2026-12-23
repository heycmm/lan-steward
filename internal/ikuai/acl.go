package ikuai

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// Domain-block rules are enforced as a per-device iKuai ACL drop entry. The
// router API has no atomic create-or-verify operation, so every write is
// followed by a full readback before LAN Steward records it as active.
const (
	aclPath    = "/api/v4.0/security/acl-rules"
	aclMaxBody = 2 << 20
)

var aclBlockedPorts = []string{"80", "443", "8080"}

type aclSelector struct {
	Custom []string `json:"custom"`
	Object []any    `json:"object"`
}

type aclWindow struct {
	Type      string `json:"type"`
	Weekdays  string `json:"weekdays"`
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	Comment   string `json:"comment"`
}

type aclTime struct {
	Custom []aclWindow `json:"custom"`
	Object []any       `json:"object"`
}

type aclRequestBody struct {
	Tagname     string      `json:"tagname"`
	Action      string      `json:"action"`
	Dir         string      `json:"dir"`
	Ctdir       int         `json:"ctdir"`
	Iinterface  string      `json:"iinterface"`
	Ointerface  string      `json:"ointerface"`
	SrcAddrInv  int         `json:"src_addr_inv"`
	DstAddrInv  int         `json:"dst_addr_inv"`
	SrcType     int         `json:"src_type"`
	DstType     int         `json:"dst_type"`
	SrcAreaCode string      `json:"src_area_code"`
	DstAreaCode string      `json:"dst_area_code"`
	SrcAddr     aclSelector `json:"src_addr"`
	DstAddr     aclSelector `json:"dst_addr"`
	SrcPort     aclSelector `json:"src_port"`
	DstPort     aclSelector `json:"dst_port"`
	Src6Addr    aclSelector `json:"src6_addr"`
	Dst6Addr    aclSelector `json:"dst6_addr"`
	Src6Mode    int         `json:"src6_mode"`
	Dst6Mode    int         `json:"dst6_mode"`
	Src6Suffix  string      `json:"src6_suffix"`
	Dst6Suffix  string      `json:"dst6_suffix"`
	Prio        int         `json:"prio"`
	Protocol    string      `json:"protocol"`
	IPType      string      `json:"ip_type"`
	Comment     string      `json:"comment"`
	Enabled     string      `json:"enabled"`
	Time        aclTime     `json:"time"`
}

type aclReadRow struct {
	ID       int    `json:"id"`
	Tagname  string `json:"tagname"`
	Action   string `json:"action"`
	Protocol string `json:"protocol"`
	Enabled  string `json:"enabled"`
	IPType   string `json:"ip_type"`
	SrcAddr  struct {
		Custom []string `json:"custom"`
	} `json:"src_addr"`
	DstAddr struct {
		Custom []string `json:"custom"`
	} `json:"dst_addr"`
	DstPort struct {
		Custom []string `json:"custom"`
	} `json:"dst_port"`
}

type aclEnvelope struct {
	Code    *int            `json:"code"`
	RowID   *int            `json:"rowid"`
	Results json.RawMessage `json:"results"`
}

func validACLRuleTag(tag string) bool {
	if len(tag) < 1 || len(tag) > 15 {
		return false
	}
	for _, c := range tag {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func validACLClient(client string) bool {
	ip, err := netip.ParseAddr(client)
	return err == nil && ip.Is4() && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast()
}

func validACLIPs(ips []string) bool {
	if len(ips) == 0 || len(ips) > 16 {
		return false
	}
	seen := make(map[string]bool, len(ips))
	for _, raw := range ips {
		ip, err := netip.ParseAddr(raw)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			return false
		}
		normalized := ip.String()
		if normalized != raw || seen[normalized] {
			return false
		}
		seen[normalized] = true
	}
	return true
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func aclRequest(ctx context.Context, client *http.Client, method, address, token string, body any) (aclEnvelope, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return aclEnvelope{}, errors.New("invalid ACL request body")
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, payload)
	if err != nil {
		return aclEnvelope{}, errors.New("invalid iKuai ACL request URL")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return aclEnvelope{}, errors.New("iKuai ACL HTTPS request failed")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, aclMaxBody+1))
	if err != nil || len(raw) > aclMaxBody {
		return aclEnvelope{}, errors.New("iKuai ACL response is incomplete or too large")
	}
	if resp.StatusCode != http.StatusOK {
		return aclEnvelope{}, fmt.Errorf("iKuai ACL HTTP %d", resp.StatusCode)
	}
	var out aclEnvelope
	if json.Unmarshal(raw, &out) != nil || out.Code == nil {
		return aclEnvelope{}, errors.New("iKuai ACL response envelope is invalid")
	}
	if *out.Code != 0 {
		return aclEnvelope{}, fmt.Errorf("iKuai ACL API code %d", *out.Code)
	}
	return out, nil
}

func readACL(ctx context.Context, client *http.Client, base, token string) ([]aclReadRow, error) {
	rows := make([]aclReadRow, 0)
	total := -1
	for page := 1; page <= maxPages; page++ {
		address := fmt.Sprintf("%s%s?page=%d&limit=%d", base, aclPath, page, pageSize)
		raw, err := getAt(ctx, client, address, token)
		if err != nil {
			return nil, fmt.Errorf("iKuai GET ACL rules page %d: %w", page, err)
		}
		var result struct {
			Data  []aclReadRow `json:"data"`
			Total *int         `json:"total"`
		}
		if json.Unmarshal(raw, &result) != nil || result.Total == nil || *result.Total < 0 || len(result.Data) > pageSize || len(rows)+len(result.Data) > *result.Total {
			return nil, errors.New("iKuai ACL list is invalid or inconsistent")
		}
		if page == 1 {
			total = *result.Total
		}
		if *result.Total != total {
			return nil, errors.New("iKuai ACL total changed during read")
		}
		rows = append(rows, result.Data...)
		if len(rows) == total {
			return rows, nil
		}
		if len(result.Data) == 0 {
			break
		}
	}
	return nil, fmt.Errorf("iKuai ACL list incomplete: got %d of %d", len(rows), total)
}

func matchingACL(row aclReadRow, tag, client string, ips []string) bool {
	return row.Tagname == tag && row.Action == "drop" && row.Protocol == "any" && row.Enabled == "yes" && row.IPType == "4" &&
		sameStringSet(row.SrcAddr.Custom, []string{client}) && sameStringSet(row.DstAddr.Custom, ips) &&
		sameStringSet(row.DstPort.Custom, aclBlockedPorts)
}

func aclRuleBody(tag, client string, ips []string, enabled bool) aclRequestBody {
	state := "no"
	if enabled {
		state = "yes"
	}
	empty := aclSelector{Custom: []string{}, Object: []any{}}
	ports := aclSelector{Custom: slices.Clone(aclBlockedPorts), Object: []any{}}
	return aclRequestBody{
		Tagname: tag, Action: "drop", Dir: "forward", Ctdir: 0,
		Iinterface: "any", Ointerface: "any",
		SrcAddrInv: 0, DstAddrInv: 0, SrcType: 0, DstType: 0,
		SrcAreaCode: "", DstAreaCode: "",
		SrcAddr: aclSelector{Custom: []string{client}, Object: []any{}},
		DstAddr: aclSelector{Custom: slices.Clone(ips), Object: []any{}},
		SrcPort: empty, DstPort: ports, Src6Addr: empty, Dst6Addr: empty,
		Src6Mode: 0, Dst6Mode: 0, Src6Suffix: "", Dst6Suffix: "",
		Prio: 50, Protocol: "any", IPType: "4", Comment: "LAN Steward domain block", Enabled: state,
		Time: aclTime{Custom: []aclWindow{{
			Type: "weekly", Weekdays: "1234567", StartTime: "00:00", EndTime: "23:59", Comment: "",
		}}, Object: []any{}},
	}
}

// CreateDomainACL creates and verifies a per-device iKuai ACL drop rule for a
// resolved domain. Callers must only pass validated IPv4 addresses.
func CreateDomainACL(ctx context.Context, cfg Config, tag, client string, ips []string) (int, error) {
	return createDomainACL(ctx, cfg, tag, client, ips, nil)
}

func createDomainACL(ctx context.Context, cfg Config, tag, client string, ips []string, roots *x509.CertPool) (int, error) {
	if !validACLRuleTag(tag) || !validACLClient(client) || !validACLIPs(ips) {
		return 0, errors.New("invalid iKuai domain ACL parameters")
	}
	httpClient, base, err := gatewayClient(cfg, roots)
	if err != nil {
		return 0, err
	}
	defer httpClient.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	created, err := aclRequest(ctx, httpClient, http.MethodPost, base+aclPath, cfg.Token, aclRuleBody(tag, client, ips, true))
	if err != nil {
		return 0, err
	}
	if created.RowID == nil || *created.RowID <= 0 {
		return 0, errors.New("iKuai ACL create response did not include a rule ID")
	}
	id := *created.RowID
	rows, err := readACL(ctx, httpClient, base, cfg.Token)
	if err == nil {
		found := false
		for _, row := range rows {
			if row.ID == id && matchingACL(row, tag, client, ips) {
				found = true
				break
			}
		}
		if found {
			return id, nil
		}
		err = errors.New("iKuai ACL readback did not match the requested domain block")
	}
	// A failed readback leaves an unknown router row. Best-effort cleanup, but
	// keep the original error so the caller does not record a block as active.
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cleanupCancel()
	_, _ = aclRequest(cleanupCtx, httpClient, http.MethodDelete, base+aclPath+"/"+strconv.Itoa(id), cfg.Token, nil)
	return 0, fmt.Errorf("iKuai domain ACL verification failed: %w", err)
}

// DeleteDomainACL removes a managed ACL row and verifies it is gone.
func DeleteDomainACL(ctx context.Context, cfg Config, id int) error {
	return deleteDomainACL(ctx, cfg, id, nil)
}

func deleteDomainACL(ctx context.Context, cfg Config, id int, roots *x509.CertPool) error {
	if id <= 0 {
		return errors.New("invalid iKuai ACL rule ID")
	}
	httpClient, base, err := gatewayClient(cfg, roots)
	if err != nil {
		return err
	}
	defer httpClient.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := aclRequest(ctx, httpClient, http.MethodDelete, base+aclPath+"/"+strconv.Itoa(id), cfg.Token, nil); err != nil {
		return err
	}
	rows, err := readACL(ctx, httpClient, base, cfg.Token)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ID == id {
			return errors.New("iKuai ACL rule still present after delete")
		}
	}
	return nil
}
