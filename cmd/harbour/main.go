// Command harbour is the Harbour control plane.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hhhug000/harbour/internal/api"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/db"
	"github.com/hhhug000/harbour/internal/github"
	"github.com/hhhug000/harbour/internal/health"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/hhhug000/harbour/internal/source"
	"github.com/hhhug000/harbour/web"
)

func main() {
	command := "serve"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch command {
	case "serve":
		err = serve(ctx)
	case "migrate":
		err = migrate(ctx)
	case "healthcheck":
		err = health.Probe("http://127.0.0.1:8080/readyz")
	default:
		err = fmt.Errorf("unknown command %q (want serve, migrate or healthcheck)", command)
	}
	if err != nil {
		slog.Error("harbour stopped", "command", command, "error", err)
		os.Exit(1)
	}
}

func migrate(ctx context.Context) error {
	pool, err := db.Connect(ctx, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	return db.Migrate(ctx, pool)
}

func serve(ctx context.Context) error {
	cfg, err := config.LoadControl()
	if err != nil {
		return err
	}
	var previous [][]byte
	if cfg.PreviousMasterKey != nil {
		previous = append(previous, cfg.PreviousMasterKey)
	}
	sealer, err := crypto.NewSealer(cfg.MasterKey, previous...)
	if err != nil {
		return err
	}
	pool, err := db.Connect(ctx, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	appsSvc := &apps.Service{Pool: pool, Sealer: sealer, Zone: cfg.AppsDomain, PublicURL: cfg.PublicURL}
	gh := &github.Service{
		Pool: pool, Sealer: sealer, Config: cfg.GitHub, RedirectURL: cfg.PublicURL.String() + "/auth/github/callback",
		WebURL: "https://github.com", APIURL: "https://api.github.com",
	}
	appsSvc.RepoAccess = gh.RepoAccess
	engine := &rollout.Engine{
		Pool: pool, Apps: appsSvc, Registry: cfg.Registry, Build: cfg.Build, DataDir: cfg.DataDir,
		Git: &source.Git{AllowPrivate: cfg.GitAllowPrivate}, GitHubSource: gh.CloneSource, Drain: 10 * time.Second, ClaimTimeout: 90 * time.Second,
	}
	if err := appsSvc.EnsureNodes(ctx, cfg.BootstrapNodes); err != nil {
		return err
	}
	handler, err := api.New(api.Deps{
		DB: pool, Auth: auth.New(pool, sealer, cfg), Apps: appsSvc, Rollout: engine, GitHub: gh,
		PublicURL: cfg.PublicURL, RouterToken: cfg.RouterToken, MaxUploadBytes: cfg.MaxUploadBytes, Dist: web.Dist(),
	})
	if err != nil {
		return err
	}
	if len(cfg.Providers) == 0 {
		slog.Warn("nobody can sign in: HARBOUR_AUTH_PROVIDERS is empty")
	}
	slog.Info("harbour-control listening", "addr", cfg.Addr, "url", cfg.PublicURL.String())
	if cfg.Registry.Prefix == "" {
		slog.Warn("nothing can be built: HARBOUR_REGISTRY is empty")
	}
	ctx, stop := context.WithCancel(ctx)
	worker := make(chan error, 1)
	go func() {
		defer stop()
		worker <- engine.Run(ctx, 4)
	}()
	// Long polls and log streams end with ctx; their clients reconnect.
	err = health.Serve(ctx, &http.Server{Addr: cfg.Addr, Handler: handler, BaseContext: func(net.Listener) context.Context { return ctx }})
	stop()
	return errors.Join(err, <-worker)
}
