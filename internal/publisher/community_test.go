package publisher

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"reflect"
	"testing"

	"lansteward/internal/feed"
)

func fixtureArchive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	w := tar.NewWriter(z)
	if err := w.WriteHeader(&tar.Header{Name: "dlc-snapshot/LICENSE", Mode: 0600, Size: int64(len(license))}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(license); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"first": `include:ignored
			regexp:some.com
			keyword:key.com
			domain:news.synthetic.com @attribute
			full:api.synthetic.com # note
			Shared.Synthetic.com.
			news.synthetic.com
			preferred.synthetic.com
			manual.synthetic.com
			google.com
			qq.com
			github.io
			user.github.io
			127.0.0.1
			com.cn
			one-label
			无效.com`,
		"second":  "full:shared.synthetic.com\npreferred.synthetic.com\ntwo.synthetic.com\n",
		"ignored": "ignored.synthetic.com\n",
		"empty":   " # no entries\n",
	} {
		if err := w.WriteHeader(&tar.Header{Name: "dlc-snapshot/data/" + name, Mode: 0600, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []io.Closer{w, z} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func TestCommunity(t *testing.T) {
	path := fixtureArchive(t)
	first := spec{Name: "A", Category: "media", Files: []string{"first"}, Exact: []string{"manual.synthetic.com"}}
	second := spec{Name: "B", Category: "tools", Files: []string{"data/second"}, Suffix: []string{"preferred.synthetic.com"}}
	want := []feed.Rule{
		{Name: "A", Category: "media", Suffix: []string{"news.synthetic.com"}, Exact: []string{"api.synthetic.com", "manual.synthetic.com"}},
		{Name: "B", Category: "tools", Suffix: []string{"preferred.synthetic.com", "two.synthetic.com"}, Exact: []string{}},
	}
	for _, list := range [][]spec{{first, second}, {second, first}} {
		got, err := community(path, list)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("community returned %v, error %v", got, err)
		}
	}
	for _, bad := range []spec{
		{Name: "C", Category: "tools", Suffix: []string{"manual.synthetic.com"}},
		{Name: "C", Category: "tools", Exact: []string{"*.synthetic.com"}},
		{Name: "C", Category: "tools", Files: []string{"empty"}},
		{Name: "C", Category: "tools", Files: []string{"missing"}},
		{Name: "C", Category: "tools", Files: []string{"../invalid"}},
	} {
		if _, err := community(path, []spec{first, bad}); err == nil {
			t.Fatal("accepted invalid source or manual conflict")
		}
	}
}
