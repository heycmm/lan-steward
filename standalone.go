package main

import (
	"errors"
	"fmt"
	"os"
)

func observeOnly() bool { return os.Getenv("STEWARD_OBSERVE_ONLY") == "true" }

// A standby observer has no targets and never opens a packet capture socket.
func (s *service) standby() bool {
	return observeOnly() && s.cfg.LANAccess && len(s.cfg.Clients) == 0 && os.Getenv("STEWARD_METER") == "off"
}

func standalone() bool { return os.Getenv("STEWARD_STANDALONE") == "true" }

// An isolated gateway uses a dedicated state volume and locally available
// rules. Do not silently resume scheduled jobs from a hybrid installation.
func validateStandalone(cmd string) error {
	switch os.Getenv("STEWARD_OBSERVE_ONLY") {
	case "", "false":
	case "true":
		if !standalone() || os.Getenv("STEWARD_LOCAL_SESSION") != sessionCompare || os.Getenv("STEWARD_CONNECTION_ONLY") != "true" {
			return errors.New("observation requires standalone connection-only comparison mode")
		}
	default:
		return errors.New("STEWARD_OBSERVE_ONLY must be true or false")
	}
	switch os.Getenv("STEWARD_STANDALONE") {
	case "", "false":
		return nil
	case "true":
	default:
		return errors.New("STEWARD_STANDALONE must be true or false")
	}
	switch cmd {
	case "collect", "candidates", "sync":
		return errors.New("external collection and updates are unavailable in standalone mode")
	}
	for _, name := range []string{"STEWARD_IKUAI_TIMER_FILE", "IKUAI_URL", "IKUAI_TLS_NAME", "IKUAI_TOKEN", "IKUAI_TOKEN_FILE", "AI_ENDPOINT", "AI_MODEL", "AI_KEY"} {
		if os.Getenv(name) != "" {
			return fmt.Errorf("remove %s from the standalone gateway", name)
		}
	}
	// The supervisor intentionally lacks access to the private state volume.
	// Only the unprivileged process that loads the catalog can inspect it.
	if cmd != "serve" && cmd != "review" {
		return nil
	}
	if _, err := os.Lstat(catalogFile); err == nil {
		return errors.New("standalone mode needs its own state volume without a private router catalog")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
