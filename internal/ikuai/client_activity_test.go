package ikuai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	activityIP   = "192.0.2.42"
	activityMAC  = "02:00:00:00:00:aa"
	activeDevice = `{"ip_addr":"192.0.2.42","mac":"02-00-00-00-00-AA","timestamp":1700000000}`
)

func activityServer(t *testing.T, handler http.HandlerFunc) *ActivityReader {
	t.Helper()
	cfg, roots := testGateway(t, handler)
	reader, err := NewActivityReader(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reader.client.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	t.Cleanup(reader.Close)
	return reader
}

func TestActivitySnapshot(t *testing.T) {
	var appCalls atomic.Int32
	reader := activityServer(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-only" || q.Get("limit") != "500" || r.TLS.ServerName == "" {
			t.Error("expected authenticated HTTPS reads only")
			http.Error(w, "", 403)
			return
		}
		switch r.URL.Path {
		case onlinePath:
			if len(q) != 2 || q.Get("page") != "1" {
				t.Error("invalid online request")
			}
			fmt.Fprintf(w, `{"code":0,"results":{"total":2,"data":[{"ip_addr":"192.0.2.43","mac":"02:00:00:00:00:aa","timestamp":1700000001},%s]}}`, activeDevice)
		case clientAppsPath:
			if len(q) != 3 || q.Get("ip") != activityIP || q.Get("mac") != activityMAC {
				t.Error("incorrect app scope")
			}
			switch appCalls.Add(1) {
			case 1:
				w.WriteHeader(http.StatusTooManyRequests)
			case 2:
				fmt.Fprint(w, `{"code":0,"results":{"data":[{"appid":0,"appname":"Unknown","total":0,"conn_cnt":18,"upload":37,"download":501},{"appid":8,"appname":" Example ","proto1_name":"1000:1099","proto2_name":"1010:1019","total":10987654321,"total_up":10987654317,"total_down":4}]}}`)
			case 3:
				fmt.Fprint(w, `{"code":0,"results":{"data":[{"appid":8,"appname":"Example","total_up":0,"total_down":1}]}}`)
			case 4:
				fmt.Fprint(w, `{"code":0,"results":{"data":[]}}`)
			default:
				t.Error("too many requests")
			}
		default:
			t.Error("unexpected request path")
		}
	})
	got, err := reader.Sample(t.Context(), activityIP, activityMAC)
	if err != nil || !got.Online || got.OnlineSince != 1700000000 || got.DeviceValid || len(got.Apps) != 2 || got.Apps[0].Total != 0 ||
		got.Apps[1] != (ClientApp{ID: 8, Name: "Example", Level1: "1000:1099", Level2: "1010:1019", Total: 10987654321}) {
		t.Fatalf("invalid snapshot after retry: %v", err)
	}
	next, err := reader.Sample(t.Context(), activityIP, activityMAC)
	if err != nil || !next.Online || len(next.Apps) != 1 || next.Apps[0].Total != 1 {
		t.Fatal("counter resets must be observable as new absolute values")
	}
	empty, err := reader.Sample(t.Context(), activityIP, activityMAC)
	if err != nil || !empty.Online || empty.Apps == nil || len(empty.Apps) != 0 {
		t.Fatal("online empty data must be distinct from offline")
	}
}

func TestActivityRereadsInconsistentOnlineTable(t *testing.T) {
	var reads, apps atomic.Int32
	reader := activityServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == clientAppsPath {
			apps.Add(1)
			fmt.Fprint(w, `{"code":0,"results":{"data":[]}}`)
			return
		}
		page := r.URL.Query().Get("page")
		switch reads.Add(1) {
		case 1:
			fmt.Fprintf(w, `{"code":0,"results":{"total":2,"data":[%s]}}`, activeDevice)
		case 2:
			if page != "2" {
				t.Error("expected the second page")
			}
			fmt.Fprint(w, `{"code":0,"results":{"total":2,"data":[]}}`)
		case 3:
			if page != "1" {
				t.Error("expected a complete new read")
			}
			fmt.Fprint(w, `{"code":0,"results":{"total":1,"data":[{"ip_addr":"192.0.2.42","mac":"02:00:00:00:00:aa","timestamp":1700000001,"total_up":4294967296,"total_down":9}]}}`)
		default:
			fmt.Fprint(w, `{"code":0,"results":{"total":1,"data":[]}}`)
		}
	})
	got, err := reader.Sample(t.Context(), activityIP, activityMAC)
	if err != nil || !got.DeviceValid || got.DeviceBytes != 4294967305 || got.UploadBytes != 4294967296 || got.DownloadBytes != 9 || got.OnlineSince != 1700000001 || reads.Load() != 3 {
		t.Fatalf("expected only the fresh online snapshot: %v", err)
	}
	_, err = reader.Sample(t.Context(), activityIP, activityMAC)
	if !errors.Is(err, errInconsistentTotals) || reads.Load() != 5 || apps.Load() != 1 {
		t.Fatal("retry must stop after the second inconsistent snapshot without reading applications")
	}
}

func TestActivityDeviceCounters(t *testing.T) {
	for _, tc := range []struct {
		extra  string
		valid  bool
		reject bool
	}{
		{`"total_up":0,"total_down":0`, true, false},
		{`"total_up":123`, false, false},
		{`"total_up":null,"total_down":3`, false, false},
		{`"total_up":-1,"total_down":42`, false, true},
		{`"total_up":1,"total_down":9223372036854775807`, false, true},
		{`"total_up":9223372036854775808,"total_down":0`, false, true},
	} {
		row := strings.TrimSuffix(activeDevice, "}") + "," + tc.extra + "}"
		table, err := decodeOnline([]json.RawMessage{json.RawMessage(row)})
		if err != nil {
			t.Fatal(err)
		}
		got, err := table.snapshot(activityIP, activityMAC)
		if (err != nil) != tc.reject || got.DeviceValid != tc.valid || got.DeviceBytes != 0 || got.Online == tc.reject {
			t.Fatalf("unexpected device counter validity for %s: %v", tc.extra, err)
		}
	}
}

func TestActivityChecksAllOwners(t *testing.T) {
	var calls atomic.Int32
	reader := activityServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != onlinePath {
			t.Error("never read traffic for an offline or conflicting target")
			http.Error(w, "", 400)
			return
		}
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"code":0,"results":{"total":1,"data":[{"ip_addr":"192.0.2.43","mac":"02:00:00:00:00:aa","timestamp":1700000000}]}}`)
		case 2:
			fmt.Fprintf(w, `{"code":0,"results":{"total":2,"data":[%s]}}`, activeDevice)
		case 3:
			if r.URL.Query().Get("page") != "2" {
				t.Error("expected next page")
			}
			fmt.Fprint(w, `{"code":0,"results":{"total":2,"data":[{"ip_addr":"192.0.2.42","mac":"02:00:00:00:00:bb","timestamp":1700000001}]}}`)
		default:
			t.Error("unexpected read")
		}
	})
	offline, err := reader.Sample(t.Context(), activityIP, activityMAC)
	if err != nil || offline.Online || offline.Apps != nil || offline.OnlineSince != 0 {
		t.Fatal("neighbor is not the requested endpoint")
	}
	got, err := reader.Sample(t.Context(), activityIP, activityMAC)
	if !errors.Is(err, ErrClientConflict) || got.Online || got.Apps != nil || calls.Load() != 3 {
		t.Fatal("expected owner conflict")
	}
	if _, err := reader.Sample(t.Context(), activityIP, "invalid"); err == nil || calls.Load() != 3 {
		t.Fatal("invalid MAC must not reach router")
	}
}

func TestActivityRejectsInvalidTraffic(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"duplicate", `{"data":[{"appid":4,"appname":"private","total":7},{"appid":4,"appname":"private","total":7}]}`},
		{"negative", `{"data":[{"appid":4,"appname":"private","total":-1}]}`},
		{"overflow", `{"data":[{"appid":4,"appname":"private","total_up":9223372036854775807,"total_down":1}]}`},
		{"partial", `{"total":2,"data":[{"appid":4,"appname":"private","total":42}]}`},
		{"mismatch", `{"data":[{"appid":4,"appname":"private","total":0,"total_up":1,"total_down":0}]}`},
		{"no counters", `{"data":[{"appid":4,"appname":"private","conn_cnt":10,"upload":1000,"download":1000}]}`},
		{"null data", `{"data":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apps, err := decodeClientApps([]byte(tc.body))
			if err == nil || apps != nil || strings.Contains(err.Error(), "private") {
				t.Fatal("expected a sanitized error without partial data")
			}
		})
	}
	reader := activityServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == onlinePath {
			fmt.Fprintf(w, `{"code":0,"results":{"total":1,"data":[%s]}}`, activeDevice)
			return
		}
		http.Redirect(w, r, "/private", http.StatusFound)
	})
	_, err := reader.Sample(context.Background(), activityIP, activityMAC)
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatal("expected redirect rejection")
	}
	for _, value := range []string{activityIP, activityMAC, "test-only", "private", "%3A"} {
		if strings.Contains(err.Error(), value) {
			t.Fatal("request or response leaked into error text")
		}
	}
}

func TestActivityAppsPagination(t *testing.T) {
	var first strings.Builder
	for i := 0; i < pageSize; i++ {
		if i > 0 {
			first.WriteByte(',')
		}
		fmt.Fprintf(&first, `{"appid":%d,"appname":"App%d","total":%d}`, i+1, i+1, i)
	}
	reader := activityServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == onlinePath {
			fmt.Fprintf(w, `{"code":0,"results":{"total":1,"data":[%s]}}`, activeDevice)
			return
		}
		q := r.URL.Query()
		if q.Get("ip") != activityIP || q.Get("mac") != activityMAC || q.Get("limit") != "500" {
			t.Error("incorrect application scope")
		}
		switch q.Get("page") {
		case "", "1":
			fmt.Fprintf(w, `{"code":0,"results":{"total":501,"data":[%s]}}`, first.String())
		case "2":
			fmt.Fprint(w, `{"code":0,"results":{"total":501,"data":[{"appid":501,"appname":"Last","total":500}]}}`)
		default:
			t.Error("unexpected page")
		}
	})
	got, err := reader.Sample(t.Context(), activityIP, activityMAC)
	if err != nil || !got.Online || len(got.Apps) != 501 || got.Apps[500].ID != 501 || got.Apps[500].Total != 500 {
		t.Fatalf("multi-page application table: %v, apps=%d", err, len(got.Apps))
	}
}

func TestActivitySamplingRound(t *testing.T) {
	const peerIP, peerMAC = "192.0.2.43", "02:00:00:00:00:bb"
	const peer = `{"ip_addr":"192.0.2.43","mac":"0200000000bb","timestamp":1700000001,"total_up":17,"total_down":25}`
	var tables, apps atomic.Int32
	reader := activityServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case onlinePath:
			switch tables.Add(1) {
			case 1:
				fmt.Fprintf(w, `{"code":0,"results":{"total":2,"data":[%s,%s]}}`, activeDevice, peer)
			case 2:
				fmt.Fprintf(w, `{"code":0,"results":{"total":3,"data":[%s,%s,%s]}}`, activeDevice, peer, activeDevice)
			case 3:
				http.Error(w, "", http.StatusForbidden)
			default:
				fmt.Fprint(w, `{"code":0,"results":{"total":0,"data":[]}}`)
			}
		case clientAppsPath:
			apps.Add(1)
			q := r.URL.Query()
			if q.Get("ip") == activityIP && q.Get("mac") == activityMAC {
				fmt.Fprint(w, `{"code":0,"results":{"data":[]}}`)
			} else if q.Get("ip") == peerIP && q.Get("mac") == peerMAC {
				fmt.Fprint(w, `{"code":0,"results":{"data":[{"appid":7,"appname":"Example","total":50}]}}`)
			} else {
				t.Error("incorrect application scope")
			}
		default:
			t.Error("unexpected request")
		}
	})
	var wg sync.WaitGroup
	wg.Add(2)
	for _, device := range []struct {
		ip, mac string
		bytes   int64
		apps    int
	}{{activityIP, activityMAC, 0, 0}, {peerIP, peerMAC, 42, 1}} {
		go func() {
			defer wg.Done()
			got, err := reader.SampleAt(t.Context(), device.ip, device.mac, 100)
			if err != nil || !got.Online || got.DeviceBytes != device.bytes || len(got.Apps) != device.apps {
				t.Errorf("incorrect client result: %v", err)
			}
		}()
	}
	wg.Wait()
	if tables.Load() != 1 || apps.Load() != 2 {
		t.Fatal("expected a single inventory and two independent app requests")
	}
	if _, err := reader.SampleAt(t.Context(), activityIP, activityMAC, 101); !errors.Is(err, ErrClientConflict) {
		t.Fatal("duplicate owner accepted")
	}
	if other, err := reader.SampleAt(t.Context(), peerIP, peerMAC, 101); err != nil || !other.Online || tables.Load() != 2 || apps.Load() != 3 {
		t.Fatal("one conflict affected a different owner")
	}
	if _, err := reader.SampleAt(t.Context(), peerIP, peerMAC, 102); err == nil {
		t.Fatal("served previous table after error")
	}
	if got, err := reader.SampleAt(t.Context(), peerIP, peerMAC, 102); err != nil || got.Online || tables.Load() != 4 || apps.Load() != 3 {
		t.Fatal("failed round not replaced with new inventory")
	}
}

func TestActivityRoundCancellation(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	reader := activityServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"code":0,"results":{"total":0,"data":[]}}`)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := reader.SampleAt(ctx, activityIP, activityMAC, 42)
		first <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("inventory did not start")
	}
	wait, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if _, err := reader.SampleAt(wait, activityIP, activityMAC, 42); !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Fatal("a canceled waiter must release its own request")
	}
	cancel()
	if !errors.Is(<-first, context.Canceled) {
		t.Fatal("caller cancellation not respected")
	}
	if _, err := reader.SampleAt(t.Context(), activityIP, activityMAC, 42); err != nil || calls.Load() != 2 {
		t.Fatal("canceled request must not poison the round")
	}
	reader.round.expires = time.Now().Add(-time.Second)
	if _, err := reader.SampleAt(t.Context(), activityIP, activityMAC, 42); err != nil || calls.Load() != 3 {
		t.Fatal("expired table reused")
	}
}
