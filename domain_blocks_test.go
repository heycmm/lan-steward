package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"lansteward/internal/ikuai"
)

func TestDomainBlocksAddListDeleteAndPersist(t *testing.T) {
	old, _ := os.Getwd()
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	origResolver, origCreate, origDelete := domainResolver, domainACLCreate, domainACLDelete
	defer func() {
		domainResolver, domainACLCreate, domainACLDelete = origResolver, origCreate, origDelete
	}()
	var createdTag, createdClient string
	var createdIPs []string
	var deletedID int
	domainResolver = func(context.Context, string) ([]string, error) {
		return []string{"121.229.91.220", "121.229.155.118"}, nil
	}
	domainACLCreate = func(_ context.Context, _ ikuai.Config, tag, client string, ips []string) (int, error) {
		createdTag, createdClient, createdIPs = tag, client, slices.Clone(ips)
		return 42, nil
	}
	domainACLDelete = func(_ context.Context, _ ikuai.Config, id int) error {
		deletedID = id
		return nil
	}

	s := &service{
		native: []*nativeTimer{{nativeBinding: nativeBinding{Client: "192.168.31.244"}}},
		router: &nativeSource{cfg: ikuai.Config{}},
	}
	blocks, err := s.addDomainBlock(context.Background(), "192.168.31.244", "Gate-Obt.NQF.QQ.COM.")
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 || blocks[0].Domain != "gate-obt.nqf.qq.com" || blocks[0].RuleID != 42 || blocks[0].Client != "192.168.31.244" ||
		!slices.Equal(blocks[0].IPs, []string{"121.229.91.220", "121.229.155.118"}) {
		t.Fatalf("unexpected block %+v", blocks)
	}
	if createdTag == "" || len(createdTag) > 15 || createdClient != "192.168.31.244" || !slices.Equal(createdIPs, blocks[0].IPs) {
		t.Fatalf("unexpected ACL create call %q %q %v", createdTag, createdClient, createdIPs)
	}
	info, err := os.Stat(".state/domain-blocks.json")
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("state file mode or existence: %v %v", info, err)
	}
	if _, err := s.addDomainBlock(context.Background(), "192.168.31.244", "gate-obt.nqf.qq.com"); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("duplicate error = %v", err)
	}
	if _, err := s.addDomainBlock(context.Background(), "192.168.31.209", "gate-obt.nqf.qq.com"); err == nil {
		t.Fatal("accepted a client without a native binding")
	}
	if _, err := s.addDomainBlock(context.Background(), "192.168.31.244", "https://gate-obt.nqf.qq.com/path"); err == nil {
		t.Fatal("accepted invalid host input")
	}

	loaded := &service{native: s.native}
	if err := loaded.loadDomainBlocks(); err != nil || len(loaded.domainBlocks) != 1 || loaded.domainBlocks[0].ID != blocks[0].ID {
		t.Fatalf("load = %v %+v", err, loaded.domainBlocks)
	}
	out, err := s.deleteDomainBlock(context.Background(), blocks[0].ID)
	if err != nil || len(out) != 0 || deletedID != 42 {
		t.Fatalf("delete = %+v %v deleted=%d", out, err, deletedID)
	}
	if _, err := s.deleteDomainBlock(context.Background(), blocks[0].ID); err == nil {
		t.Fatal("deleted missing block twice")
	}
}

func TestDomainBlocksRollbackWhenPersistFails(t *testing.T) {
	old, _ := os.Getwd()
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	origResolver, origCreate, origDelete := domainResolver, domainACLCreate, domainACLDelete
	defer func() {
		domainResolver, domainACLCreate, domainACLDelete = origResolver, origCreate, origDelete
	}()
	domainResolver = func(context.Context, string) ([]string, error) { return []string{"121.229.91.220"}, nil }
	domainACLCreate = func(context.Context, ikuai.Config, string, string, []string) (int, error) { return 7, nil }
	cleanup := 0
	domainACLDelete = func(_ context.Context, _ ikuai.Config, id int) error {
		cleanup = id
		return nil
	}
	// A directory at the snapshot path makes the atomic rename fail even
	// when the Linux image build runs tests as root.
	if err := os.MkdirAll(domainBlocksFile, 0700); err != nil {
		t.Fatal(err)
	}
	s := &service{native: []*nativeTimer{{nativeBinding: nativeBinding{Client: "192.168.31.244"}}}, router: &nativeSource{}}
	if _, err := s.addDomainBlock(context.Background(), "192.168.31.244", "gate-obt.nqf.qq.com"); err == nil {
		t.Fatal("expected state persistence failure")
	}
	if cleanup != 7 || len(s.domainBlocks) != 0 {
		t.Fatalf("ACL rollback = %d blocks=%v", cleanup, s.domainBlocks)
	}
}

func TestDomainBlocksHTTP(t *testing.T) {
	old, _ := os.Getwd()
	dir := t.TempDir()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	origResolver, origCreate, origDelete := domainResolver, domainACLCreate, domainACLDelete
	defer func() {
		domainResolver, domainACLCreate, domainACLDelete = origResolver, origCreate, origDelete
	}()
	domainResolver = func(context.Context, string) ([]string, error) { return []string{"121.229.91.220"}, nil }
	domainACLCreate = func(context.Context, ikuai.Config, string, string, []string) (int, error) { return 3, nil }
	domainACLDelete = func(context.Context, ikuai.Config, int) error { return nil }
	s := &service{native: []*nativeTimer{{nativeBinding: nativeBinding{Client: "192.168.31.244"}}}, router: &nativeSource{}}

	add := httptest.NewRequest(http.MethodPost, "/api/domain-blocks/add", strings.NewReader(`{"client":"192.168.31.244","domain":"gate-obt.nqf.qq.com"}`))
	add.SetPathValue("action", "add")
	rec := httptest.NewRecorder()
	s.domainBlocksHTTP(rec, add)
	if rec.Code != 200 {
		t.Fatalf("add status %d body %s", rec.Code, rec.Body.String())
	}
	var view struct {
		Supported bool          `json:"supported"`
		Blocks    []domainBlock `json:"blocks"`
	}
	if json.NewDecoder(rec.Body).Decode(&view) != nil || !view.Supported || len(view.Blocks) != 1 {
		t.Fatalf("unexpected add response %+v", view)
	}
	get := httptest.NewRequest(http.MethodGet, "/api/domain-blocks?client=192.168.31.244", nil)
	rec = httptest.NewRecorder()
	s.domainBlocksHTTP(rec, get)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "gate-obt.nqf.qq.com") {
		t.Fatalf("get status %d body %s", rec.Code, rec.Body.String())
	}
	bad := httptest.NewRequest(http.MethodPost, "/api/domain-blocks/add", strings.NewReader(`{"client":"192.168.31.244","domain":"bad"}`))
	bad.SetPathValue("action", "add")
	rec = httptest.NewRecorder()
	s.domainBlocksHTTP(rec, bad)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status %d", rec.Code)
	}
	// Errors from the router must not expose arbitrary details.
	domainACLCreate = func(context.Context, ikuai.Config, string, string, []string) (int, error) {
		return 0, errors.New("secret router detail")
	}
	add = httptest.NewRequest(http.MethodPost, "/api/domain-blocks/add", strings.NewReader(`{"client":"192.168.31.244","domain":"example.com"}`))
	add.SetPathValue("action", "add")
	rec = httptest.NewRecorder()
	s.domainBlocksHTTP(rec, add)
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("router failure status %d body %s", rec.Code, rec.Body.String())
	}
}
