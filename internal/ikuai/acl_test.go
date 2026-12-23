package ikuai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"
)

func TestCreateAndDeleteDomainACL(t *testing.T) {
	var mu sync.Mutex
	var row json.RawMessage
	var methods []string
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-only" || r.URL.Path != aclPath && r.URL.Path != aclPath+"/7" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["action"] != "drop" || body["protocol"] != "any" || body["enabled"] != "yes" {
				t.Error("unexpected ACL create body")
			}
			row = json.RawMessage(`{"id":7,"tagname":"ls-01234567","action":"drop","protocol":"any","enabled":"yes","ip_type":"4","src_addr":{"custom":["192.168.31.244"],"object":{}},"dst_addr":{"custom":["121.229.91.220","121.229.155.118"],"object":{}},"dst_port":{"custom":["80","443","8080"],"object":{}}}`)
			io.WriteString(w, `{"code":0,"message":"Success","rowid":7}`)
		case http.MethodGet:
			mu.Lock()
			body := row
			mu.Unlock()
			if body == nil {
				io.WriteString(w, `{"code":0,"results":{"data":[],"total":0}}`)
				return
			}
			io.WriteString(w, `{"code":0,"results":{"data":[`+string(body)+`],"total":1}}`)
		case http.MethodDelete:
			mu.Lock()
			row = nil
			mu.Unlock()
			io.WriteString(w, `{"code":0,"message":"Success"}`)
		}
	})
	ips := []string{"121.229.91.220", "121.229.155.118"}
	id, err := createDomainACL(context.Background(), cfg, "ls-01234567", "192.168.31.244", ips, roots)
	if err != nil || id != 7 {
		t.Fatalf("create = %d, %v", id, err)
	}
	if err := deleteDomainACL(context.Background(), cfg, 7, roots); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 4 || methods[0] != "POST" || methods[1] != "GET" || methods[2] != "DELETE" || methods[3] != "GET" {
		t.Fatalf("unexpected call sequence %v", methods)
	}
}

func TestDomainACLRejectsBadInputsAndReadbackMismatch(t *testing.T) {
	if _, err := createDomainACL(context.Background(), Config{}, "toolong-tag-12345", "192.168.31.244", []string{"121.229.91.220"}, nil); err == nil {
		t.Fatal("accepted oversized tag")
	}
	if _, err := createDomainACL(context.Background(), Config{}, "ls-ok", "not-an-ip", []string{"121.229.91.220"}, nil); err == nil {
		t.Fatal("accepted invalid client")
	}
	if _, err := createDomainACL(context.Background(), Config{}, "ls-ok", "192.168.31.244", []string{"192.168.1.1"}, nil); err == nil {
		t.Fatal("accepted private destination")
	}

	var deleted bool
	cfg, roots := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			io.WriteString(w, `{"code":0,"rowid":9}`)
		case http.MethodGet:
			io.WriteString(w, `{"code":0,"results":{"data":[{"id":9,"tagname":"wrong","action":"drop","protocol":"any","enabled":"yes","ip_type":"4"}],"total":1}}`)
		case http.MethodDelete:
			deleted = true
			io.WriteString(w, `{"code":0}`)
		}
	})
	if _, err := createDomainACL(context.Background(), cfg, "ls-readback", "192.168.31.244", []string{"121.229.91.220"}, roots); err == nil {
		t.Fatal("accepted mismatched ACL readback")
	}
	if !deleted {
		t.Fatal("did not clean up unverified ACL row")
	}
}
