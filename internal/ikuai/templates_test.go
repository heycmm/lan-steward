package ikuai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPolicyTemplates(t *testing.T) {
	t.Run("read both pages before filtering and omit private fields", func(t *testing.T) {
		var calls atomic.Int32
		cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.TLS.ServerName == "" || r.Header.Get("Authorization") != "Bearer test-only" || r.URL.Query().Get("limit") != "500" {
				t.Error("expected authenticated read-only HTTPS request")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if calls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			switch r.URL.Path + "#" + r.URL.Query().Get("page") {
			case groupsPath + "#1":
				fmt.Fprint(w, `{"code":0,"results":{"proto_total":2,"proto_data":[{"group_name":"Video","group_value":[{"proto":"TV","comment":"private"},{"proto":" TV "}]}]}}`)
			case groupsPath + "#2":
				fmt.Fprint(w, `{"code":0,"results":{"proto_total":2,"proto_data":[{"group_name":"Empty","group_value":[]}]}}`)
			case rulesPath + "#1":
				fmt.Fprint(w, `{"code":0,"results":{"total":4,"data":[{"id":12,"action":"allow","tagname":"private"},{"id":13,"tagname":"Other","action":"drop","app_proto":{"custom":[],"object":[]}}]}}`)
			case rulesPath + "#2":
				fmt.Fprint(w, `{"code":0,"results":{"total":4,"data":[{"id":14,"action":"drop","tagname":"Prior","enabled":"no","src_addr":"192.0.2.25","time":"private","app_proto":{"custom":["Show"],"object":[{"gp_name":"Video","gid":3}]}},{"id":15,"action":"drop","tagname":"Active","enabled":"yes","app_proto":{"object":[{"gp_name":"Video"}]}}]}}`)
			default:
				t.Error("unexpected request")
				w.WriteHeader(http.StatusBadRequest)
			}
		})
		got, err := templates(context.Background(), cfg, roots)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(got)
		const want = `{"groups":[{"name":"Video","members":["TV"]},{"name":"Empty","members":[]}],"legacy":[{"name":"Prior","enabled":false,"apps":["Show"],"groups":["Video"]},{"name":"Active","enabled":true,"apps":[],"groups":["Video"]}]}`
		if err != nil || calls.Load() != 5 || string(raw) != want {
			t.Fatal("unexpected policy comparison schema, page count or private data")
		}
	})
	for _, tc := range []struct{ name, body, problem string }{
		{"empty", `{"code":0,"results":{"total":0,"data":[]}}`, ""},
		{"partial", `{"code":0,"results":{"total":1,"data":[]}}`, "inconsistent totals"},
		{"invalid", `{"code":0,"results":{"total":1,"data":[{"action":"drop","enabled":"yes","app_proto":{"custom":["private",2]}}]}}`, "invalid app_proto"},
		{"duplicate", `{"code":0,"results":{"total":2,"data":[{"id":9,"action":"allow"},{"id":9,"action":"allow"}]}}`, "duplicate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == groupsPath {
					fmt.Fprint(w, `{"code":0,"results":{"proto_total":0,"proto_data":[]}}`)
					return
				}
				fmt.Fprint(w, tc.body)
			})
			got, err := templates(context.Background(), cfg, roots)
			if tc.problem == "" {
				if err != nil || got.Groups == nil || got.Legacy == nil || len(got.Groups)+len(got.Legacy) != 0 {
					t.Fatal("empty tables must encode as empty lists")
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), "private") || got.Groups != nil || got.Legacy != nil {
				t.Fatal("expected sanitized error, no partial snapshot")
			}
		})
	}
}
