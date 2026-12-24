// Command console serves the management UI and the private gateway socket.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// net/http can include client input in handshake and connection error messages.
type privateLog struct{}

func (privateLog) Write(p []byte) (int, error) {
	slog.Warn("console connection error")
	return len(p), nil
}

func runConsole(ctx context.Context) error {
	hash, err := os.ReadFile("/private/password.hash")
	if err != nil {
		return errors.New("cannot read bcrypt password file")
	}
	ui, err := newConsole(consoleConfig{
		user:         os.Getenv("STEWARD_ADMIN_USER"),
		origin:       os.Getenv("STEWARD_ORIGIN"),
		cidr:         os.Getenv("STEWARD_ADMIN_CIDR"),
		vpnIP:        os.Getenv("STEWARD_ADMIN_VPN_IP"),
		relayPort:    os.Getenv("STEWARD_CONSOLE_PORT"),
		hash:         bytes.TrimSpace(hash),
		stableDir:    os.Getenv("STEWARD_ANDROID_STABLE_DIR"),
		stableSigner: os.Getenv("STEWARD_ANDROID_STABLE_SIGNER_SHA256"),
		sessions:     "/sessions", site: "/site", downloads: "/downloads", socket: "/run/console/steward.sock",
	})
	if err != nil {
		return err
	}
	defer ui.transport.CloseIdleConnections()
	defer ui.ruleTransport.CloseIdleConnections()
	server := &http.Server{
		Addr: ":8443", Handler: ui,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 2 * time.Minute, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(privateLog{}, "", 0),
	}
	done := make(chan error, 1)
	go func() {
		if ui.useTLS {
			done <- server.ListenAndServeTLS("/private/console.crt", "/private/console.key")
			return
		}
		done <- server.ListenAndServe()
	}()
	cleanup := time.NewTicker(10 * time.Minute)
	defer cleanup.Stop()
	for {
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			if err := server.Shutdown(stop); err != nil {
				return errors.New("console shutdown timed out")
			}
			return nil
		case <-done:
			if ui.useTLS {
				return errors.New("HTTPS listener stopped, check certificate, key and port 8443")
			}
			return errors.New("HTTP listener stopped, check port 8443")
		case now := <-cleanup.C:
			if err := ui.store.prune(now.Unix()); err != nil {
				slog.Error("failed to prune expired sessions")
			}
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := runConsole(ctx); err != nil {
		slog.Error("console stopped", "reason", err)
		os.Exit(1)
	}
}
