package advisor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRecommend(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("unexpected advisor request")
		}
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "test" || len(req.Messages) != 2 ||
			req.Messages[0].Role != "system" || req.Messages[1].Role != "user" ||
			req.Messages[1].Content != `[{"id":"c1","category":"视频","queries":90,"budget":60}]` {
			t.Error("expected category-level DNS counts only")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"id\":\"c1\",\"reason\":\"查询 90 次，超过参考值 60 次。\",\"action\":\"review\"}"}}]}`)
	}))
	defer server.Close()
	cfg := Config{Endpoint: server.URL + "/v1/chat/completions", Model: "test", APIKey: "test-key"}
	facts := []Fact{{ID: "c1", Category: "视频", Queries: 90, Budget: 60}}
	advice, err := Recommend(context.Background(), cfg, facts)
	if err != nil || calls.Load() != 2 || advice != (Advice{ID: "c1", Reason: "查询 90 次，超过参考值 60 次。", Action: "review"}) {
		t.Fatalf("expected successful recommendation on retry, got %v error %v", advice, err)
	}
}

func TestRejectUnsafeAdvice(t *testing.T) {
	for _, content := range []string{
		`{"id":"other","action":"review","reason":"分类待确认"}`,
		`{"id":"c1","action":"change_gateway","reason":"不可执行"}`,
		`{"id":"c1","action":"observe","reason":"   "}`,
		`{"id":"c1","action":"review","reason":"待确认","command":"apply"}`,
		`{"id":"c1","id":"c1","action":"review","reason":"待确认"}`,
		`{"id":"c1","action":"review","reason":"待确认"} {}`,
	} {
		body := fmt.Sprintf(`{"choices":[{"message":{"content":%q}}]}`, content)
		if _, err := parse([]byte(body), []Fact{{ID: "c1"}}); err == nil {
			t.Fatalf("accepted invalid advice %s", content)
		}
	}
}

func TestRejectRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("redirect was followed")
		}
		http.Redirect(w, r, "/secret", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	cfg := Config{Endpoint: server.URL, Model: "test", APIKey: "secret"}
	_, err := Recommend(context.Background(), cfg, []Fact{{ID: "c1", Category: "视频"}})
	if err == nil || !strings.Contains(err.Error(), "307") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("expected sanitized redirect error, got %v", err)
	}
}
