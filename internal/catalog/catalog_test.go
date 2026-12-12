package catalog

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"lansteward/internal/ikuai"
)

func TestPublicAndObservedCatalog(t *testing.T) {
	page := []byte(`<script>
	const oldProtocolData = [{"name":"ignored"}];
	const newProtocolData = [
		{"name":"single"},
		{"name":"group","children":[
			{"name":"second"},
			{"name":"sub","children":[{"name":"third"}]}
		]}
	];
	render();
	</script>`)
	public, err := parse(page)
	want := []Entry{
		{Name: "single", Category: "single"},
		{Name: "second", Category: "group"},
		{Name: "third", Category: "group", Subcategory: "sub"},
	}
	if err != nil || !reflect.DeepEqual(public, want) {
		t.Fatalf("unexpected public hierarchy: %v, err %v", public, err)
	}
	records := []ikuai.Record{
		{ID: 0, Name: "single", Category: "unclassified"},
		{ID: 41, Name: "third", Category: "group", Subcategory: "sub", Bytes: 127},
		{ID: 44, Name: "local", Category: "added"},
	}
	merged, err := Merge(public, records)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(public, want) || len(merged) != 4 || merged[1].ID != nil ||
		merged[2].ID == nil || *merged[2].ID != 41 || merged[3].Name != "local" || merged[3].ID == nil || *merged[3].ID != 44 {
		t.Fatalf("unexpected merge: %v", merged)
	}
	body, err := json.Marshal(merged)
	if err != nil || !strings.Contains(string(body), `"id":0`) || strings.Contains(string(body), "bytes") {
		t.Fatalf("unexpected catalog serialization %s: %v", body, err)
	}
}

func TestRejectInvalidCatalog(t *testing.T) {
	for _, source := range []string{
		`[]`, `[{"name":"a"}`, `[{"name":"a"},{"name":"a"}]`, `[{"name":"a","children":[]}]`,
		`[{"name":"a","children":[{"name":"b","children":[{"name":"c","children":[{"name":"d"}]}]}]}]`,
	} {
		if _, err := parse([]byte(marker + source)); err == nil {
			t.Fatalf("accepted malformed catalog %s", source)
		}
	}
	public := []Entry{{Name: "a", Category: "大类", Subcategory: "子类"}}
	for _, rows := range [][]ikuai.Record{
		{{Name: "a", Category: "其他大类", Subcategory: "子类"}},
		{{Name: "a", Category: "大类", Subcategory: "其他子类"}},
		{{Name: "a", Category: "大类", ID: 1}, {Name: "b", Category: "大类", ID: 1}},
		{{Name: "a", Category: "大类", ID: 1}, {Name: "a", Category: "大类", ID: 2}},
	} {
		if _, err := Merge(public, rows); err == nil {
			t.Fatal("accepted conflicting application identities")
		}
	}
}
