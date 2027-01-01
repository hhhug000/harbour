// Command harbour-cli is the harbour command people run on their own machine.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/hhhug000/harbour/internal/cli"
)

var version = "dev" // set when building

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Run(ctx, version, os.Args[1:]))
}
