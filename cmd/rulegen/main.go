// Command rulegen signs a deterministic public feed. It never reads router data.
package main

import (
	"fmt"
	"log/slog"
	"os"

	"lansteward/internal/publisher"
)

func main() {
	if len(os.Args) != 5 {
		fmt.Fprintln(os.Stderr, "usage: rulegen archive seed previous-json output-dir")
		os.Exit(2)
	}
	if err := publisher.Generate(os.Args[1], os.Args[2], os.Args[3], os.Args[4]); err != nil {
		slog.Error("rule generation stopped", "error", err)
		os.Exit(1)
	}
}
