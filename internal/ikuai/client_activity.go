package ikuai

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"lansteward/internal/usage"
)

const (
	onlinePath     = "/api/v4.0/monitoring/clients-online"
	clientAppsPath = "/api/v4.0/monitoring/clients/app-protocols/load"
)

// ErrClientConflict means the requested address cannot be attributed uniquely.
var ErrClientConflict = errors.New("iKuai online address has a conflicting or ambiguous owner")

// These transport-neutral types are also used by offline replay.
type ClientSnapshot = usage.Snapshot
type ClientApp = usage.App

// ActivityReader shares the online inventory within one scheduled second.
// Application counters and all router rule requests remain independent.
type ActivityReader struct {
	client *http.Client
	base   string
	token  string
	mu     sync.Mutex
	round  *onlineRound
}

type onlineRound struct {
	at      int64
	expires time.Time
	ready   chan struct{}
	table   onlineTable
	err     error
}

type onlineOwner struct {
	mac    string
	device ClientSnapshot
	err    error
}

type onlineTable map[string]onlineOwner

func NewActivityReader(cfg Config) (*ActivityReader, error) {
	client, base, err := gatewayClient(cfg, nil)
	if err != nil {
		return nil, err
	}
	return &ActivityReader{client: client, base: base, token: cfg.Token}, nil
}

func (r *ActivityReader) Close() {
	r.client.CloseIdleConnections()
}

func canonicalMAC(raw string) (string, error) {
	var mac net.HardwareAddr
	var err error
	if len(raw) == 12 {
		mac, err = hex.DecodeString(raw)
	} else {
		mac, err = net.ParseMAC(raw)
	}
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return "", errors.New("iKuai requires a valid unicast client MAC")
	}
	return mac.String(), nil
}

// Sample always reads a fresh online table, even for sequential calls.
func (r *ActivityReader) Sample(ctx context.Context, ip, mac string) (ClientSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return r.sample(ctx, ip, mac, r.readOnline)
}

// SampleAt coalesces online reads for one scheduler tick. Each device keeps
// its own request deadline and independently verifies its expected identity.
func (r *ActivityReader) SampleAt(ctx context.Context, ip, mac string, at int64) (ClientSnapshot, error) {
	if at <= 0 {
		return ClientSnapshot{}, errors.New("invalid iKuai sampling second")
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	return r.sample(ctx, ip, mac, func(ctx context.Context) (onlineTable, error) {
		return r.onlineAt(ctx, at)
	})
}

func (r *ActivityReader) sample(ctx context.Context, ip, mac string, inventory func(context.Context) (onlineTable, error)) (ClientSnapshot, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() || !addr.IsGlobalUnicast() || addr.As4()[0] == 0 || addr.As4()[0] >= 224 {
		return ClientSnapshot{}, errors.New("iKuai requires a unicast client IPv4 address")
	}
	identity, err := canonicalMAC(mac)
	if err != nil {
		return ClientSnapshot{}, err
	}
	table, err := inventory(ctx)
	if err != nil {
		return ClientSnapshot{}, err
	}
	if err = ctx.Err(); err != nil {
		return ClientSnapshot{}, err
	}
	snapshot, err := table.snapshot(ip, identity)
	if err != nil {
		return ClientSnapshot{}, fmt.Errorf("iKuai GET %s HTTP 200: %w", onlinePath, err)
	}
	if !snapshot.Online {
		return ClientSnapshot{}, nil
	}
	snapshot.Apps, err = r.apps(ctx, ip, identity)
	if err != nil {
		return ClientSnapshot{}, fmt.Errorf("iKuai GET %s limit %d: %w", clientAppsPath, pageSize, err)
	}
	return snapshot, nil
}

// Only the first caller loads a round. Closing ready publishes an immutable
// result. Neither the network nor other callers' waits hold the reader lock.
func (r *ActivityReader) onlineAt(ctx context.Context, at int64) (onlineTable, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r.mu.Lock()
		round := r.round
		if round == nil || !time.Now().Before(round.expires) || round.at < at {
			round = &onlineRound{at: at, expires: time.Now().Add(time.Second), ready: make(chan struct{})}
			r.round = round
			r.mu.Unlock()

			round.table, round.err = r.readOnline(ctx)
			r.mu.Lock()
			if round.err == nil {
				round.err = ctx.Err()
			}
			if round.err != nil && r.round == round {
				r.round = nil
			}
			close(round.ready)
			r.mu.Unlock()
			return round.table, round.err
		}
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-round.ready:
		}
		// A short-lived leader cannot cancel other devices' requests.
		if errors.Is(round.err, context.Canceled) || errors.Is(round.err, context.DeadlineExceeded) {
			continue
		}
		// The published table is immutable; round.at is at least the caller's
		// requested second, so an older waiter may safely use this newer read.
		return round.table, round.err
	}
}

func (r *ActivityReader) readOnline(ctx context.Context) (onlineTable, error) {
	rows, err := templateRows(ctx, r.client, r.base, r.token, onlinePath, "total", "data")
	if errors.Is(err, errInconsistentTotals) && ctx.Err() == nil {
		// Membership may change during pagination. Never mix pages from
		// separate reads or accept a partial list of possible owners.
		slog.WarnContext(ctx, "retrying inconsistent iKuai online snapshot", "path", onlinePath, "attempt", 2)
		rows, err = templateRows(ctx, r.client, r.base, r.token, onlinePath, "total", "data")
	}
	if err != nil {
		return nil, err
	}
	table, err := decodeOnline(rows)
	if err != nil {
		return nil, fmt.Errorf("iKuai GET %s HTTP 200: %w", onlinePath, err)
	}
	return table, nil
}

func (t onlineTable) snapshot(ip, identity string) (ClientSnapshot, error) {
	owner, found := t[ip]
	if !found {
		return ClientSnapshot{}, nil
	}
	if owner.mac != identity {
		return ClientSnapshot{}, ErrClientConflict
	}
	return owner.device, owner.err
}

// Keep malformed counters and duplicate owners local to the affected IP.
// A row without an address could hide another owner, invalidating the table.
func decodeOnline(rows []json.RawMessage) (onlineTable, error) {
	table := make(onlineTable, len(rows))
	for _, raw := range rows {
		var row struct {
			IP        string `json:"ip_addr"`
			MAC       string `json:"mac"`
			Timestamp int64  `json:"timestamp"`
			Up        *int64 `json:"total_up"`
			Down      *int64 `json:"total_down"`
		}
		err := json.Unmarshal(raw, &row)
		if row.IP == "" {
			return nil, errors.New("invalid online client data")
		}
		identity, macErr := canonicalMAC(row.MAC)
		_, duplicate := table[row.IP]
		owner := onlineOwner{mac: identity}
		switch {
		case duplicate || macErr != nil:
			owner.err = ErrClientConflict
		case err != nil || row.Up != nil && *row.Up < 0 || row.Down != nil && *row.Down < 0:
			owner.err = errors.New("invalid online device counters")
		case row.Timestamp <= 0:
			owner.err = errors.New("invalid online timestamp")
		case row.Up != nil && row.Down != nil && *row.Up > math.MaxInt64-*row.Down:
			owner.err = errors.New("online device byte count overflow")
		default:
			owner.device = ClientSnapshot{Online: true, OnlineSince: row.Timestamp}
			if row.Up != nil && row.Down != nil {
				owner.device.DeviceBytes = *row.Up + *row.Down
				owner.device.DownloadBytes = *row.Down
				owner.device.UploadBytes = *row.Up
				owner.device.DeviceValid = true
			}
		}
		table[row.IP] = owner
	}
	return table, nil
}

func (r *ActivityReader) apps(ctx context.Context, ip, mac string) ([]ClientApp, error) {
	out := make([]ClientApp, 0)
	seen := make(map[int64]bool)
	expected := -1
	for page := 1; page <= maxPages; page++ {
		address := fmt.Sprintf("%s%s?ip=%s&mac=%s&limit=%d", r.base, clientAppsPath, url.QueryEscape(ip), url.QueryEscape(mac), pageSize)
		if page > 1 {
			address += fmt.Sprintf("&page=%d", page)
		}
		rows, total, err := r.appsPage(ctx, address)
		if err != nil {
			return nil, err
		}
		if page == 1 {
			if total == nil && len(rows) == pageSize {
				return nil, errors.New("HTTP 200: invalid or truncated client application table")
			}
			if total != nil {
				expected = *total
			}
		} else if total != nil && *total != expected {
			return nil, fmt.Errorf("HTTP 200: inconsistent client application total, expected %d, reported %d", expected, *total)
		}
		for _, app := range rows {
			if seen[app.ID] {
				return nil, fmt.Errorf("HTTP 200: duplicate application identity %d across pages", app.ID)
			}
			seen[app.ID] = true
			out = append(out, app)
		}
		if expected >= 0 {
			if len(out) > expected {
				return nil, errors.New("HTTP 200: client application table exceeds its total")
			}
			if len(out) == expected {
				return out, nil
			}
		} else if len(rows) < pageSize {
			return out, nil
		}
		if len(rows) == 0 {
			return nil, errors.New("HTTP 200: truncated client application table")
		}
	}
	return nil, errors.New("iKuai client application table exceeds page limit")
}

func (r *ActivityReader) appsPage(ctx context.Context, address string) ([]ClientApp, *int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, errors.New("invalid client application request")
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("Accept", "application/json")
	for attempt := 1; ; attempt++ {
		raw, retry, err := fetch(r.client, req)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if err == nil {
			return decodeClientAppsPage(raw)
		}
		if !retry || attempt >= 3 {
			return nil, nil, err
		}
		slog.WarnContext(ctx, "retrying iKuai GET", "path", clientAppsPath, "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
		}
	}
}

type appCounters struct {
	ID     *int64 `json:"appid"`
	Name   string `json:"appname"`
	Level1 string `json:"proto1_name"`
	Level2 string `json:"proto2_name"`
	Total  *int64 `json:"total"`
	Up     *int64 `json:"total_up"`
	Down   *int64 `json:"total_down"`
}

// Rates and open connection counts are not cumulative traffic.
func cumulativeBytes(row appCounters) (int64, error) {
	invalid := errors.New("invalid cumulative application counters")
	if row.Total != nil && *row.Total < 0 {
		return 0, invalid
	}
	if row.Up == nil && row.Down == nil && row.Total != nil {
		return *row.Total, nil
	}
	if row.Up == nil || row.Down == nil || *row.Up < 0 || *row.Down < 0 || *row.Up > math.MaxInt64-*row.Down {
		return 0, invalid
	}
	sum := *row.Up + *row.Down
	if row.Total != nil && *row.Total != sum {
		return 0, invalid
	}
	return sum, nil
}

func decodeClientApps(raw json.RawMessage) ([]ClientApp, error) {
	apps, total, err := decodeClientAppsPage(raw)
	if err != nil {
		return nil, err
	}
	if (total != nil && *total != len(apps)) || (total == nil && len(apps) == pageSize) {
		return nil, errors.New("HTTP 200: invalid or truncated client application table")
	}
	return apps, nil
}

func decodeClientAppsPage(raw json.RawMessage) ([]ClientApp, *int, error) {
	var table struct {
		Data  []appCounters `json:"data"`
		Total *int          `json:"total"`
	}
	if json.Unmarshal(raw, &table) != nil || table.Data == nil || len(table.Data) > pageSize || table.Total != nil && *table.Total < 0 {
		return nil, nil, errors.New("HTTP 200: invalid or truncated client application table")
	}
	out := make([]ClientApp, 0, len(table.Data))
	seen := make(map[int64]bool, len(table.Data))
	for i, row := range table.Data {
		name := strings.TrimSpace(row.Name)
		if row.ID == nil || *row.ID < 0 || name == "" || seen[*row.ID] {
			return nil, nil, fmt.Errorf("HTTP 200: missing, invalid or duplicate application identity at row %d", i+1)
		}
		total, err := cumulativeBytes(row)
		if err != nil {
			return nil, nil, fmt.Errorf("HTTP 200 row %d: %w", i+1, err)
		}
		seen[*row.ID] = true
		out = append(out, ClientApp{ID: *row.ID, Name: name, Level1: strings.TrimSpace(row.Level1), Level2: strings.TrimSpace(row.Level2), Total: total})
	}
	return out, table.Total, nil
}
