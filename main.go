package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"lansteward/internal/advisor"
	"lansteward/internal/gateway"
	"lansteward/internal/ikuai"
	"lansteward/internal/meter"
	"lansteward/internal/resolver"
)

const commandUsage = "lan-steward [demo | review | sync | collect | candidates | plan | serve]"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		slog.Error("LAN Steward stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	cmd := "demo"
	if len(args) > 1 {
		return errors.New(commandUsage)
	}
	if len(args) == 1 {
		cmd = args[0]
	}
	if err := validateStandalone(cmd); err != nil {
		return err
	}
	if cmd == "serve" || cmd == "review" || cmd == "sync" {
		if err := os.MkdirAll(".state", 0700); err != nil {
			return err
		}
		dir, err := os.Open(".state")
		if err != nil {
			return err
		}
		defer dir.Close()
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return fmt.Errorf("cannot lock .state, stop other review/serve/sync processes first: %w", err)
		}
	}
	switch cmd {
	case "-h", "--help", "help":
		fmt.Println(commandUsage)
		return nil
	case "sync":
		var c settings
		if _, err := os.Stat("config.json"); err == nil {
			c, err = config()
			if err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_, err := synchronize(ctx, c.Hosts)
		return err
	case "collect":
		return collectLocal(ctx)
	case "candidates":
		cfg, err := sourceConfig()
		if err != nil {
			return err
		}
		items, err := ikuai.Candidates(ctx, cfg)
		if err != nil {
			return err
		}
		if err := writePrivate(candidateFile, items); err != nil {
			return err
		}
		slog.Info("candidates ready for manual review", "count", len(items))
		return nil
	case "plan", "serve", "supervise":
		c, err := config()
		if err != nil {
			return err
		}
		if cmd == "supervise" {
			if len(c.Clients) == 0 {
				return errors.New("use STEWARD_METER=off without local clients")
			}
			backend := os.Getenv("STEWARD_METER")
			if backend == "" {
				backend = "packet"
			}
			return meter.Supervise(ctx, c.Config, backend)
		}
		if cmd == "plan" {
			script, err := gateway.Script(c.Config)
			if err != nil {
				return err
			}
			_, err = fmt.Print(script)
			return err
		}
		return start(ctx, c, cmd)
	case "demo", "review":
		c := settings{Config: gateway.Config{Clients: []string{"192.0.2.42", "192.0.2.43"}}, Budget: 150}
		if cmd == "review" {
			if _, err := os.Stat("config.json"); err == nil {
				local, err := config()
				if err != nil {
					return err
				}
				c.Hosts = local.Hosts
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return start(ctx, c, cmd)
	default:
		return errors.New(commandUsage)
	}
}

func start(ctx context.Context, c settings, mode string) error {
	panel, err := consoleFor(mode, os.Getenv("STEWARD_CONSOLE_TRANSPORT"), os.Getenv("STEWARD_CONSOLE_PORT"))
	if err != nil {
		return err
	}
	var idx *index
	if mode == "demo" {
		idx, err = loadIndex(nil, []mapping{})
	} else {
		idx, err = readIndex(c.Hosts)
	}
	if err != nil {
		return err
	}
	model := advisor.Config{Endpoint: os.Getenv("AI_ENDPOINT"), Model: os.Getenv("AI_MODEL"), APIKey: os.Getenv("AI_KEY")}
	if (model.Endpoint == "") != (model.Model == "") {
		return errors.New("set both AI_ENDPOINT and AI_MODEL")
	}
	s := &service{panel: panel, cfg: c, index: idx, model: model, demo: mode == "demo", preview: mode == "review", paused: make(map[scope]time.Time)}
	if mode == "serve" {
		if err := s.bindNative(os.Getenv("STEWARD_IKUAI_TIMER_FILE")); err != nil {
			return err
		}
		if s.router != nil {
			defer s.router.reader.Close()
		}
		if err := s.loadDomainBlocks(); err != nil {
			return err
		}
	}
	if s.demo || s.preview {
		s.sample()
	} else if err := s.restoreBlocks(); err != nil {
		return err
	}
	if err := s.initQuotas(); err != nil {
		return err
	}
	if mode != "demo" && panel.transport != "" && os.Getenv("STEWARD_CONTAINER") == "1" && !standalone() {
		if err := s.openUpdates(); err != nil {
			return err
		}
	}
	ln, err := panel.listen()
	if err != nil {
		return err
	}
	listeners := []net.Listener{ln}
	if len(s.native) > 0 && panel.transport == "unix" && !standalone() && !observeOnly() {
		secure, err := listenConsoleSocket(scopeSocket)
		if err != nil {
			return errors.Join(fmt.Errorf("listen for rule edits: %w", err), ln.Close())
		}
		listeners = append(listeners, secure)
	}
	server := &http.Server{Handler: restrictScopeSocket(s.handler()), ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8192}
	group, life := errgroup.WithContext(ctx)
	for _, timer := range s.native {
		group.Go(func() error { return s.runNative(life, timer) })
	}
	if s.usage != nil {
		group.Go(func() error { return s.runQuotas(life) })
		if s.usage.inspect != nil {
			group.Go(func() error { return s.runInspector(life) })
		}
	}
	if s.tasks != nil {
		group.Go(func() error { return s.tasks.Serve(life) })
	}
	if mode == "serve" {
		addr := netip.MustParsePrefix(c.Address).Addr().String()
		group.Go(func() error {
			return resolver.Serve(life, addr+":1053", c.DNS+":53", c.Clients, c.Peers(), s.decide, s.observe)
		})
	}
	slog.Info("LAN Steward", "mode", mode, "console", "http://"+panel.host(), "mapped_apps", len(idx.domains))
	for _, listener := range listeners {
		group.Go(func() error {
			if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		})
	}
	group.Go(func() error {
		<-life.Done()
		stop, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		return server.Shutdown(stop)
	})
	return group.Wait()
}
