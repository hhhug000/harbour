// Command harbour-router sends wildcard traffic to the right upstream.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/health"
	"github.com/hhhug000/harbour/internal/router"
)

func main() {
	run := serve
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		run = func() error { return health.Probe("http://" + health.Addr) }
	}
	if err := run(); err != nil {
		slog.Error("harbour-router stopped", "error", err)
		os.Exit(1)
	}
}

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := config.LoadRouter()
	if err != nil {
		return err
	}
	slog.Info("harbour-router listening", "addr", cfg.Addr, "static_routes", len(cfg.StaticRoutes))
	alive := func(context.Context) error { return nil }
	r := router.New(cfg.StaticRoutes, cfg.TrustedProxies)
	go r.Follow(ctx, cfg.ControlURL, cfg.Token, cfg.DataDir)
	return health.Serve(ctx,
		&http.Server{Addr: cfg.Addr, Handler: r},
		&http.Server{Addr: health.Addr, Handler: health.Handler(alive)},
	)
}
