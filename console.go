package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const (
	nativePort    = "8787"
	console       = "127.0.0.1:" + nativePort
	containerPort = "8788"
	consoleSocket = "/run/console/steward.sock"
)

// A zero binding preserves the native loopback-only console.
type consoleBinding struct {
	transport string
	published string
}

func consoleFor(mode, transport, port string) (consoleBinding, error) {
	switch transport {
	case "":
		return consoleBinding{}, nil
	case "bridge":
		if mode != "demo" && mode != "review" {
			return consoleBinding{}, errors.New("bridge console requires demo or review mode")
		}
	case "unix":
		if mode != "serve" {
			return consoleBinding{}, errors.New("unix console requires serve mode")
		}
	default:
		return consoleBinding{}, errors.New("STEWARD_CONSOLE_TRANSPORT must be empty, bridge or unix")
	}
	if port == "" {
		port = containerPort
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1024 || n > 65535 || strconv.Itoa(n) != port {
		return consoleBinding{}, errors.New("STEWARD_CONSOLE_PORT must be a decimal port from 1024 to 65535")
	}
	return consoleBinding{transport: transport, published: port}, nil
}

func (c consoleBinding) host() string {
	if c.transport == "" {
		return console
	}
	return "127.0.0.1:" + c.published
}

func healthProbe(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.EscapedPath() == "/healthz"
}

func (c consoleBinding) accepts(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) > 1 || len(origins) == 1 && origins[0] != "http://"+r.Host {
		return false
	}
	if c.transport != "" && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	port := nativePort
	if c.transport != "" {
		port = c.published
		if healthProbe(r) && r.Host == "127.0.0.1:"+containerPort {
			return true
		}
	}
	return r.Host == c.host() || r.Host == "localhost:"+port
}

func (c consoleBinding) listen() (net.Listener, error) {
	switch c.transport {
	case "":
		return net.Listen("tcp4", console)
	case "bridge":
		return net.Listen("tcp4", "0.0.0.0:"+containerPort)
	case "unix":
		return listenConsoleSocket(consoleSocket)
	default:
		return nil, errors.New("unsupported console transport")
	}
}

// Serialize the stale-socket check and bind inside a private volume. A timeout,
// permission error or changed inode is never evidence of a stale listener.
func listenConsoleSocket(path string) (net.Listener, error) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("open console volume: %w", err)
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("console volume must be owned by the service user and not writable by group or others")
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("lock console socket directory: %w", err)
	}
	if err := removeStaleSocket(path); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("bind console socket: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, errors.Join(err, ln.Close())
	}
	return ln, nil
}

func removeStaleSocket(path string) error {
	original, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if original.Mode()&os.ModeSocket == 0 {
		return errors.New("refusing to replace a non-socket at the console path")
	}
	conn, err := net.DialTimeout("unix", path, 500*time.Millisecond)
	if err == nil {
		return errors.Join(errors.New("console socket already has a listener"), conn.Close())
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("cannot confirm stale console socket: %w", err)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) {
		return errors.New("console socket changed while checking for a listener")
	}
	return os.Remove(path)
}
