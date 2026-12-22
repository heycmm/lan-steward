// Package ikuai reads today's network-wide application totals from an iKuai v4 gateway.
package ikuai

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	summaryPath = "/api/v4.0/monitoring/app-traffic-summary"
	pageSize    = 500
	maxPages    = 100
	maxBody     = 2 << 20
)

type Config struct {
	BaseURL    string
	ServerName string // Optional certificate name when dialing a LAN address.
	Token      string
}

type Record struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Subcategory string `json:"subcategory"`
	Bytes       int64  `json:"bytes"`
}

type trafficRow struct {
	ID          *int64 `json:"appid"`
	Name        string `json:"appname"`
	Category    string `json:"appname_level2"`
	Subcategory string `json:"appname_level1"`
	Bytes       *int64 `json:"total"`
}

type results struct {
	Visits []visit      `json:"data"`
	Total  *int         `json:"proto3_day_total"`
	Rows   []trafficRow `json:"proto3_day"`
}

type envelope struct {
	Code    *int    `json:"code"`
	Results results `json:"results"`
}

// Read returns a complete snapshot or an error. Bytes are traffic, not screen time.
func Read(ctx context.Context, cfg Config) ([]Record, error) {
	return read(ctx, cfg, nil)
}

func gatewayClient(cfg Config, roots *x509.CertPool) (*http.Client, string, error) {
	base, err := url.Parse(cfg.BaseURL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil ||
		base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, "", errors.New("iKuai requires an HTTPS origin without credentials, path, query or fragment")
	}
	if strings.TrimSpace(cfg.Token) == "" || strings.ContainsAny(cfg.Token, " \r\n\t") {
		return nil, "", errors.New("iKuai requires a nonempty token without whitespace")
	}

	client := &http.Client{
		Timeout:       7 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			ServerName: cfg.ServerName, RootCAs: roots, MinVersion: tls.VersionTLS12,
		}},
	}
	return client, "https://" + base.Host, nil
}

func read(ctx context.Context, cfg Config, roots *x509.CertPool) ([]Record, error) {
	client, base, err := gatewayClient(cfg, roots)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	records := make([]Record, 0)
	seen := make(map[int64]struct{})
	total := -1
	for page := 1; page <= maxPages; page++ {
		endpoint := base + summaryPath
		result, err := getPage(ctx, client, endpoint, cfg.Token, page)
		if err != nil {
			return nil, fmt.Errorf("iKuai GET %s page %d limit %d: %w", summaryPath, page, pageSize, err)
		}
		if result.Total == nil || *result.Total < 0 || result.Rows == nil {
			return nil, fmt.Errorf("iKuai summary page %d HTTP 200: missing or invalid proto3_day rows or total", page)
		}
		if page == 1 {
			total = *result.Total
		}
		if *result.Total != total || len(result.Rows) > pageSize || len(records)+len(result.Rows) > total {
			return nil, fmt.Errorf("iKuai page %d: inconsistent totals, expected %d, reported %d, read %d", page, total, *result.Total, len(records)+len(result.Rows))
		}
		for index, row := range result.Rows {
			if row.ID == nil || *row.ID < 0 || row.Bytes == nil || *row.Bytes < 0 ||
				strings.TrimSpace(row.Name) == "" || strings.TrimSpace(row.Category) == "" || strings.TrimSpace(row.Subcategory) == "" {
				return nil, fmt.Errorf("iKuai page %d row %d: invalid application ID, name, categories or byte count", page, index+1)
			}
			if _, found := seen[*row.ID]; found {
				return nil, fmt.Errorf("iKuai page %d row %d: duplicate application ID, retry snapshot", page, index+1)
			}
			seen[*row.ID] = struct{}{}
			records = append(records, Record{ID: *row.ID, Name: row.Name, Category: row.Category, Subcategory: row.Subcategory, Bytes: *row.Bytes})
		}
		if len(records) == total {
			return records, nil
		}
		if len(result.Rows) == 0 {
			break
		}
	}
	return nil, fmt.Errorf("iKuai incomplete summary: got %d of %d rows", len(records), total)
}

func getPage(ctx context.Context, client *http.Client, endpoint, token string, page int) (results, error) {
	raw, err := getResults(ctx, client, endpoint, token, page)
	if err != nil {
		return results{}, err
	}
	var out results
	if json.Unmarshal(raw, &out) != nil {
		return results{}, errors.New("HTTP 200: invalid v4 results")
	}
	return out, nil
}

// The API uses "data" for incompatible row types on different endpoints.
func getResults(ctx context.Context, client *http.Client, endpoint, token string, page int) (json.RawMessage, error) {
	return getAt(ctx, client, fmt.Sprintf("%s?page=%d&limit=%d", endpoint, page, pageSize), token)
}

func getAt(ctx context.Context, client *http.Client, address, token string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("invalid request URL")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	for attempt := 1; ; attempt++ {
		result, retryable, err := fetch(client, req)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !retryable || attempt >= 3 {
			return result, err
		}
		slog.WarnContext(ctx, "retrying iKuai GET", "path", req.URL.Path, "page", req.URL.Query().Get("page"), "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
		}
	}
}

func fetch(client *http.Client, req *http.Request) (json.RawMessage, bool, error) {
	resp, err := client.Do(req)
	if err != nil {
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			return nil, false, errors.New("TLS certificate verification failed, check server name and trust store")
		}
		return nil, true, errors.New("HTTPS request failed, check gateway connectivity and timeout")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode >= 500 || resp.StatusCode == 429, fmt.Errorf("unexpected HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, true, errors.New("HTTP 200: interrupted response")
	}
	if len(body) > maxBody {
		return nil, false, errors.New("HTTP 200: response exceeds 2 MiB")
	}
	var data struct {
		Code    *int            `json:"code"`
		Results json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(body, &data); err != nil || data.Code == nil {
		return nil, false, errors.New("HTTP 200: invalid v4 response envelope")
	}
	if *data.Code != 0 {
		return nil, false, fmt.Errorf("HTTP 200: iKuai API code %d", *data.Code)
	}
	return data.Results, false, nil
}
