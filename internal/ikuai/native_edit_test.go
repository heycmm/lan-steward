package ikuai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestProtocolEditUsesExactReviewedScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var mu sync.Mutex
	row := strings.Replace(nativeExample, `"enabled":"no"`, `"enabled":"yes"`, 1)
	groupRows := `{"id":3,"group_name":"Media","group_value":[{"proto":"Video"}]},{"id":4,"group_name":"Games","group_value":[{"proto":"A"},{"proto":"B"}]}`
	writes := 0
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName == "" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Error("expected authenticated HTTPS")
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET " + groupsPath:
			fmt.Fprintf(w, `{"code":0,"results":{"proto_total":2,"proto_data":[%s]}}`, groupRows)
		case "GET " + rulesPath, "GET " + rulesPath + "/7":
			fmt.Fprintf(w, `{"code":0,"results":{"total":1,"data":[%s]}}`, row)
		case "PUT " + rulesPath + "/7":
			writes++
			var body map[string]json.RawMessage
			if r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil || body["id"] != nil || body["ref_count"] != nil {
				t.Error("invalid PUT path or body")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if string(body["enabled"]) != `"yes"` || string(body["tagname"]) != `"quota-test"` || string(body["comment"]) != `"private-test"` || string(body["prio"]) != "20" || string(body["action"]) != `"drop"` {
				t.Error("PUT changed protected fields")
			}
			for _, key := range []string{"src_addr", "dst_addr", "time"} {
				if strings.Contains(string(body[key]), "{}") {
					t.Error("empty selectors must be arrays")
				}
			}
			var scope struct {
				Custom []string      `json:"custom"`
				Object []nativeGroup `json:"object"`
			}
			decoder := json.NewDecoder(bytes.NewReader(body["app_proto"]))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&scope); err != nil || scope.Custom == nil || scope.Object == nil {
				t.Errorf("PUT must include both selector arrays: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch writes {
			case 1:
				if !slices.Equal(scope.Custom, []string{"Two", "One"}) || !slices.Equal(scope.Object, []nativeGroup{{ID: "PROTOGP4", Name: "Games", Type: 5}}) {
					t.Error("wrong new selectors")
				}
				// Simulate firmware reordering the selector and losing an acknowledgement.
				body["app_proto"] = json.RawMessage(`{"custom":["One","Two"],"object":[{"gid":"PROTOGP4","gp_name":"Games","type":5}]}`)
				w.WriteHeader(http.StatusServiceUnavailable)
			case 2:
				if !slices.Equal(scope.Custom, []string{"One"}) || len(scope.Object) != 0 {
					t.Error("group removal did not send an empty array")
				}
			case 3:
				if len(scope.Custom) != 0 || !slices.Equal(scope.Object, []nativeGroup{{ID: "PROTOGP3", Name: "Media", Type: 5}}) {
					t.Error("direct app removal did not send an empty array")
				}
			default:
				t.Error("unexpected PUT replay")
			}
			body["id"] = json.RawMessage("7")
			b, err := json.Marshal(body)
			if err != nil {
				t.Error(err)
				return
			}
			row = string(b)
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error("unexpected route")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	e, err := newRuleEditor(cfg, roots)
	if err != nil {
		t.Fatal(err)
	}
	defer e.client.CloseIdleConnections()
	groups, err := protocolGroups(ctx, e.client, e.base, e.token)
	if err != nil || len(groups) != 2 || groups[1].ID != 4 || groups[1].Name != "Games" {
		t.Fatalf("group inventory: %v", err)
	}
	rule := enrolledRule(t)
	bound := []Group{{Name: "Media", Members: []string{"Video"}}}
	for _, step := range []struct {
		apps   []string
		groups []ProtocolGroup
	}{
		{[]string{"Two", "One"}, groups[1:]},
		{[]string{"One"}, nil},
		{nil, groups[:1]},
	} {
		edit, err := e.prepare(ctx, rule, bound, step.apps, step.groups)
		if err != nil || !edit.Enabled {
			t.Fatalf("prepare: %v", err)
		}
		data, err := json.Marshal(edit)
		if err != nil || strings.Contains(string(data), "private-test") || strings.Contains(string(data), cfg.Token) {
			t.Fatal("unsafe journal")
		}
		var pending RuleEdit
		if err := json.Unmarshal(data, &pending); err != nil {
			t.Fatal(err)
		}
		if _, err := e.reconcile(ctx, pending); !errors.Is(err, ErrRuleUnchanged) {
			t.Fatalf("unwritten transaction not recognized: %v", err)
		}
		got, err := e.apply(ctx, pending)
		if err != nil || !got.Enabled || got.Fingerprint == rule.Fingerprint || !sameNames(got.Apps, step.apps) {
			t.Fatalf("readback: %v", err)
		}
		after, err := e.reconcile(ctx, pending)
		if err != nil || after.Fingerprint != got.Fingerprint {
			t.Fatalf("restart readback: %v", err)
		}
		rule.Fingerprint = got.Fingerprint
		bound = pending.Bindings()
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 3 {
		t.Fatalf("expected three deliberate updates, got %d", writes)
	}
}

func TestProtocolEditRejectsDrift(t *testing.T) {
	t.Parallel()
	const groups = `[{"id":3,"group_name":"Media","group_value":[{"proto":"Video"}]}]`
	ctx := context.Background()
	for _, tc := range []struct {
		name, method, from, to string
		putStatus              int
	}{
		{"selector changed in detail", rulesPath + "/7", "Example", "Another", 0},
		{"router switch changed", rulesPath, `"enabled":"no"`, `"enabled":"yes"`, 0},
		{"external group changed", groupsPath, "Video", "Other", 0},
		{"router ignored update", "", "", "", http.StatusOK},
		{"router refused update", "", "", "", http.StatusForbidden},
		{"priority changed after write", rulesPath, `"prio":20`, `"prio":11`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			prepared := false
			writes := 0
			unchanged := tc.method == ""
			cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == http.MethodPut {
					writes++
					if tc.putStatus >= http.StatusBadRequest {
						w.WriteHeader(tc.putStatus)
						return
					}
					fmt.Fprint(w, `{"code":0}`)
					return
				}
				if r.Method != http.MethodGet {
					t.Error("unexpected write")
				}
				target := r.URL.Path
				if tc.method == rulesPath && target == rulesPath+"/7" {
					target = rulesPath
				}
				value := nativeExample
				if target == groupsPath {
					value = groups
				} else if unchanged {
					value = strings.Replace(value, `"enabled":"no"`, `"enabled":"yes"`, 1)
				}
				if prepared && target == tc.method && (tc.putStatus == 0 || writes > 0) {
					value = strings.Replace(value, tc.from, tc.to, 1)
					if tc.name == "priority changed after write" {
						value = strings.Replace(value, "Example", "Video", 1)
					}
				}
				if target == groupsPath {
					fmt.Fprintf(w, `{"code":0,"results":{"proto_total":1,"proto_data":%s}}`, value)
					return
				}
				fmt.Fprintf(w, `{"code":0,"results":{"total":1,"data":[%s]}}`, value)
			})
			e, err := newRuleEditor(cfg, roots)
			if err != nil {
				t.Fatal(err)
			}
			defer e.client.CloseIdleConnections()
			bound := []Group{{Name: "Media", Members: []string{"Video"}}}
			target := []ProtocolGroup{{ID: 3, Name: "Media", Members: []string{"Video"}}}
			rule := enrolledRule(t)
			if _, err := e.prepare(ctx, rule, bound, nil, nil); err == nil {
				t.Fatal("empty scope accepted")
			}
			if _, err := e.prepare(ctx, rule, bound, nil, []ProtocolGroup{{ID: 77, Name: "Media", Members: []string{"Video"}}}); err == nil {
				t.Fatal("stale ID accepted")
			}
			edit, err := e.prepare(ctx, rule, bound, []string{"Video"}, target)
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			prepared = true
			mu.Unlock()
			got, err := e.apply(ctx, edit)
			if err == nil || strings.Contains(err.Error(), "private-test") || strings.Contains(err.Error(), cfg.Token) {
				t.Fatal("expected sanitized conflict")
			}
			if unchanged != errors.Is(err, ErrRuleUnchanged) {
				t.Fatalf("incorrect receipt: %v", err)
			}
			if unchanged && (got.Fingerprint != rule.Fingerprint || !got.Enabled || !slices.Equal(got.Apps, []string{"Example"}) || !slices.Equal(got.Groups, []string{"Media"})) {
				t.Fatal("unchanged readback lost the original pin, switch or selectors")
			}
			if tc.putStatus == http.StatusForbidden && !strings.Contains(err.Error(), "HTTP 403") {
				t.Fatalf("lost the router rejection: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if writes > 1 || (writes == 1) != (tc.putStatus != 0) {
				t.Fatalf("unexpected PUT count %d", writes)
			}
			if writes == 0 && !errors.Is(err, ErrRulePreflight) {
				t.Fatalf("pre-PUT failure was not classified as preflight: %v", err)
			}
			if !slices.Equal(edit.Groups[0].Members, []string{"Video"}) {
				t.Fatal("edit mutated input")
			}
		})
	}
}
