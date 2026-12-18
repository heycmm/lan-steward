package meter

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"syscall"
	"time"

	"lansteward/internal/gateway"
)

// A failed optional classifier must not restart the router or interrupt DNS.
// Report the outage to the unprivileged policy service before retrying.
func watchInspector(ctx context.Context, c gateway.Config, writer *os.File, env []string) error {
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, "lan-inspect", append([]string{c.Interface, c.Address}, c.Clients...)...)
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = writer, os.Stderr
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 2 * time.Second
		err := cmd.Run()
		if ctx.Err() != nil {
			return nil
		}
		slog.Warn("connection inspector stopped, retrying", "error", err)
		if _, err = writer.WriteString("\n{\"ready\":false}\n"); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(10 * time.Second):
		}
	}
	return nil
}
