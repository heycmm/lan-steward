package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestConsoleModes(t *testing.T) {
	for _, tc := range []struct{ mode, transport, port, expected string }{
		{"demo", "", "", console}, {"serve", "", "9000", console},
		{"demo", "bridge", "", "127.0.0.1:8788"}, {"review", "bridge", "1024", "127.0.0.1:1024"},
		{"serve", "unix", "65535", "127.0.0.1:65535"},
		{"serve", "bridge", "", ""}, {"review", "unix", "", ""}, {"demo", "unix", "", ""}, {"demo", "other", "", ""},
		{"demo", "bridge", "1023", ""}, {"demo", "bridge", "65536", ""}, {"serve", "unix", "09000", ""},
		{"serve", "unix", "+9000", ""}, {"serve", "unix", " 9000", ""}, {"serve", "unix", "host:9000", ""},
	} {
		c, err := consoleFor(tc.mode, tc.transport, tc.port)
		if (err != nil) != (tc.expected == "") || err == nil && c.host() != tc.expected {
			t.Fatalf("unexpected console binding for %+v: %v", tc, err)
		}
	}
}

func TestConsoleLoopback(t *testing.T) {
	panel, err := consoleFor("review", "bridge", "9432")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer((&service{panel: panel}).handler())
	defer server.Close()
	client := server.Client()
	for _, tc := range []struct {
		host, path, origin string
		code               int
	}{
		{"127.0.0.1:9432", "/", "http://127.0.0.1:9432", 200},
		{"localhost:9432", "/", "http://localhost:9432", 200},
		{"127.0.0.1:9432", "/healthz", "", 200},
		{"127.0.0.1:8788", "/healthz", "", 200},
		{"localhost:8788", "/healthz", "", 403},
		{"127.0.0.1:8788", "/api/state", "", 403},
		{"127.0.0.1:8788", "/healthz", "http://other.invalid", 403},
		{"127.0.0.1:9432", "/", "http://localhost:9432", 403},
		{"localhost:9432", "/", "http://localhost:8788", 403},
		{"localhost:9432", "/", "https://localhost:9432", 403},
		{"127.0.0.1:8787", "/", "", 403},
		{"attacker.invalid:9432", "/healthz", "", 403},
	} {
		req, err := http.NewRequest(http.MethodGet, server.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != tc.code || tc.path == "/healthz" && tc.code == 200 && string(body) != "ok" {
			t.Fatalf("console request %+v returned HTTP %d, error %v", tc, resp.StatusCode, err)
		}
	}
}

func TestConsoleSocket(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("volume", 0700); err != nil {
		t.Fatal(err)
	}
	const path = "volume/steward.sock"
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := listenConsoleSocket(path); err == nil {
		t.Fatal("regular file replaced")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatal("regular file damaged")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	ln, err := listenConsoleSocket(path)
	if err != nil {
		t.Fatalf("failed to recover stale socket: %v", err)
	}
	defer ln.Close()
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		t.Fatal("invalid console socket or permissions")
	}
	if _, err := listenConsoleSocket(path); err == nil {
		t.Fatal("replaced active listener")
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}
