package ikuai

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestVerifyGroups(t *testing.T) {
	ctx := context.Background()
	if err := VerifyGroups(ctx, Config{}, nil); err != nil {
		t.Fatal(err)
	}
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != groupsPath || r.Header.Get("Authorization") != "Bearer test-only" || r.URL.Query().Get("limit") != "500" {
			t.Error("expected only authenticated protocol group reads")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Query().Get("page") {
		case "1":
			fmt.Fprint(w, `{"code":0,"results":{"proto_total":2,"proto_data":[{"id":3,"group_name":"Unrelated","group_value":[{"proto":"Ignore"}]}]}}`)
		case "2":
			fmt.Fprint(w, `{"code":0,"results":{"proto_total":2,"proto_data":[{"id":7,"group_name":"Video","ref_count":2,"group_value":[{"proto":"AppA","comment":"private"},{"proto":"AppB"},{"proto":"AppA"}]}]}}`)
		default:
			t.Error("unexpected page")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	group := Group{Name: "Video", Members: []string{"AppB", "AppA"}}
	if err := verifyGroups(ctx, cfg, []Group{group}, roots); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(group.Members, []string{"AppB", "AppA"}) {
		t.Fatal("call changed the configured order")
	}
	for _, other := range []Group{
		{Name: "Video", Members: []string{"AppA"}},
		{Name: "Video", Members: []string{"AppA", "AppB", "AppC"}},
		{Name: "Video", Members: []string{"AppA", "appb"}},
		{Name: "Missing", Members: group.Members},
	} {
		err := verifyGroups(ctx, cfg, []Group{other}, roots)
		if err == nil || strings.Contains(err.Error(), "AppA") || strings.Contains(err.Error(), cfg.Token) {
			t.Fatal("expected a sanitized group mismatch")
		}
	}
}
