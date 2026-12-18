package ikuai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const nativeExample = `{"id":7,"tagname":"quota-test","prio":20,"comment":"private-test",
"action":"drop","enabled":"no","src_addr":{"custom":["02:00:00:00:00:AB"],"object":{}},
"dst_addr":{"custom":{},"object":{}},
"app_proto":{"custom":["Example"],"object":[{"gid":"PROTOGP3","gp_name":"Media","type":5}]},
"time":{"custom":[{"type":"weekly","weekdays":"1234567","start_time":"00:00","end_time":"23:59","comment":""}],"object":{}}}`

func enrolledRule(t *testing.T) NativeRule {
	t.Helper()
	rule := NativeRule{ID: 7, MAC: "02:00:00:00:00:ab"}
	fingerprint, err := nativeFingerprint(json.RawMessage(nativeExample))
	if err != nil {
		t.Fatal(err)
	}
	rule.Fingerprint = fingerprint
	return rule
}

func TestNativeRuleLifecycle(t *testing.T) {
	var enabled atomic.Bool
	var gets, patches atomic.Int32
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName == "" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("missing authenticated HTTPS")
		}
		switch {
		case r.Method == "GET" && r.URL.Path == rulesPath:
			gets.Add(1)
			if r.URL.Query().Get("limit") != "500" {
				t.Error("incorrect limit")
			}
			if r.URL.Query().Get("page") == "1" {
				fmt.Fprint(w, `{"code":0,"results":{"total":2,"data":[{"id":5,"action":"allow"}]}}`)
				return
			}
			if r.URL.Query().Get("page") != "2" {
				t.Error("unexpected page")
			}
			row := nativeExample
			if enabled.Load() {
				row = strings.Replace(row, `"enabled":"no"`, `"enabled":"yes","ref_count":3`, 1)
				row = strings.Replace(row, `"custom":{},"object":{}`, `"object":{},"custom":{}`, 1)
			}
			fmt.Fprintf(w, `{"code":0,"results":{"total":2,"data":[%s]}}`, row)
		case r.Method == "PATCH" && r.URL.Path == rulesPath+"/7" && r.URL.RawQuery == "":
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("Content-Type") != "application/json" {
				t.Error("invalid patch")
			}
			expected := `{"enabled":"yes"}`
			if patches.Add(1) == 2 {
				expected = `{"enabled":"no"}`
			}
			if string(body) != expected {
				t.Error("only the expected enabled field may be patched")
			}
			enabled.Store(expected == `{"enabled":"yes"}`)
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error("unexpected endpoint")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	client, base, err := gatewayClient(cfg, roots)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	ctx := context.Background()
	rule := enrolledRule(t)
	current, err := readNative(ctx, client, base, cfg.Token, NativeRule{ID: rule.ID, MAC: rule.MAC})
	if err != nil || current.Enabled || current.Fingerprint != rule.Fingerprint || !slices.Equal(current.Apps, []string{"Example"}) || !slices.Equal(current.Groups, []string{"Media"}) {
		t.Fatalf("enrollment failed: %v", err)
	}
	for _, want := range []bool{true, true, false, false} {
		got, err := setRule(ctx, cfg, rule, want, roots)
		if err != nil || got.Enabled != want || enabled.Load() != want || got.Fingerprint != rule.Fingerprint {
			t.Fatalf("switch/readback failed: %v", err)
		}
	}
	if gets.Load() != 14 || patches.Load() != 2 {
		t.Fatal("expected 7 complete reads and only two state changes")
	}
}

func TestNativeRuleRejectsChangedScope(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"wrong ID", `"id":7`, `"id":9`},
		{"duplicate ID", nativeExample, nativeExample + "," + nativeExample},
		{"wrong MAC", "02:00:00:00:00:AB", "02:00:00:00:00:AC"},
		{"additional client", `"02:00:00:00:00:AB"`, `"02:00:00:00:00:AB","02:00:00:00:00:AC"`},
		{"source group", `"object":{}`, `"object":["private-test"]`},
		{"target", `"dst_addr":{"custom":{}`, `"dst_addr":{"custom":["192.0.2.1"]`},
		{"unknown inversion", `"prio":20`, `"prio":20,"src_addr_inv":1`},
		{"allow action", `"drop"`, `"allow"`},
		{"malformed schedule", "1234567", "12345"},
		{"partial day", "23:59", "22:59"},
		{"unknown state", `"enabled":"no"`, `"enabled":"other"`},
		{"priority change", `"prio":20`, `"prio":22`},
		{"owner change", "private-test", "different"},
		{"app change", "Example", "Other"},
		{"group change", "PROTOGP3", "PROTOGP4"},
		{"wrong group type", `"type":5`, `"type":3`},
		{"empty scope", `{"custom":["Example"],"object":[{"gid":"PROTOGP3","gp_name":"Media","type":5}]}`, `{"custom":{},"object":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(nativeExample, tc.from, tc.to, 1)
			count := 1
			if tc.name == "duplicate ID" {
				count = 2
			}
			cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unsafe rule write")
				}
				fmt.Fprintf(w, `{"code":0,"results":{"total":%d,"data":[%s]}}`, count, raw)
			})
			_, err := setRule(context.Background(), cfg, enrolledRule(t), true, roots)
			if err == nil || strings.Contains(err.Error(), "private-test") || strings.Contains(err.Error(), cfg.Token) {
				t.Fatal("expected sanitized scope error")
			}
		})
	}
}

func TestNativeRulePatchReadback(t *testing.T) {
	for _, tc := range []struct {
		name       string
		httpStatus int
		after      string
		success    bool
		attempts   int32
	}{
		{"ignored", 200, nativeExample, false, 1},
		{"ambiguous success", 503, strings.Replace(nativeExample, `"enabled":"no"`, `"enabled":"yes"`, 1), true, 1},
		{"scope changed after write", 503, strings.Replace(nativeExample, "Example", "Other", 1), false, 1},
		{"unavailable", 503, nativeExample, false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets, patches atomic.Int32
			cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "GET":
					row := nativeExample
					if gets.Add(1) > 1 {
						row = tc.after
					}
					fmt.Fprintf(w, `{"code":0,"results":{"total":1,"data":[%s]}}`, row)
				case "PATCH":
					if patches.Add(1) != gets.Load() {
						t.Error("write attempted without a fresh read")
					}
					w.WriteHeader(tc.httpStatus)
					fmt.Fprint(w, `{"code":0}`)
				default:
					t.Error("unexpected method")
				}
			})
			status, err := setRule(context.Background(), cfg, enrolledRule(t), true, roots)
			if (err == nil) != tc.success || status.Enabled != tc.success || patches.Load() != tc.attempts || gets.Load() != tc.attempts+1 {
				t.Fatalf("readback/retry mismatch: %v", err)
			}
		})
	}
	rule := enrolledRule(t)
	rule.Fingerprint = ""
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unenrolled request") })
	if _, err := setRule(context.Background(), cfg, rule, true, roots); err == nil {
		t.Fatal("missing fingerprint accepted")
	}
}
