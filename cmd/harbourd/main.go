// Command harbourd is the Harbour agent, one per Docker server.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/hhhug000/harbour/internal/agent"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/health"
)

func main() {
	run := serve
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		run = func() error { return health.Probe("http://" + health.Addr) }
	}
	if err := run(); err != nil {
		slog.Error("harbour-agent stopped", "error", err)
		os.Exit(1)
	}
}

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.LoadAgent()
	if err != nil {
		return err
	}
	a, err := agent.New(ctx, cfg.ControlURL, cfg.Token, cfg.AdvertiseAddr)
	if err != nil {
		return err
	}
	defer a.Close()
	slog.Info("harbour-agent connected to Docker", "advertise_addr", cfg.AdvertiseAddr.String())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	err = health.Serve(ctx, &http.Server{Addr: health.Addr, Handler: health.Handler(a.Check)})
	stop()
	<-done
	return err
}
