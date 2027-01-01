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
	"slices"
	"strings"
	"syscall"

	"github.com/hhhug000/harbour/internal/api"
	"github.com/hhhug000/harbour/internal/applogs"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/db"
	"github.com/hhhug000/harbour/internal/github"
	"github.com/hhhug000/harbour/internal/health"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/hhhug000/harbour/internal/settings"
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
	case "reset-settings":
		err = resetSettings(ctx, os.Args[2:])
	case "healthcheck":
		err = health.Probe("http://127.0.0.1:8080/readyz")
	default:
		err = fmt.Errorf("unknown command %q (want serve, migrate, reset-settings or healthcheck)", command)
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

// resetSettings undoes changes made in the admin panel, for when a mistake
// there keeps everyone out. Restart Harbour afterwards.
func resetSettings(ctx context.Context, sections []string) error {
	known := []string{"general", "login", "rollout", "builds", "limits", "scaling", "github"}
	if len(sections) == 0 {
		return fmt.Errorf("name the sections to reset: %s", strings.Join(known, ", "))
	}
	for _, section := range sections {
		if !slices.Contains(known, section) {
			return fmt.Errorf("unknown section %q (want %s)", section, strings.Join(known, ", "))
		}
	}
	pool, err := db.Connect(ctx, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	for _, section := range sections {
		tag, err := pool.Exec(ctx, `DELETE FROM settings WHERE section = $1`, section)
		if err != nil {
			return err
		}
		slog.Info("settings reset", "section", section, "was_saved", tag.RowsAffected() > 0)
	}
	return nil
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
	store, err := settings.NewStore(pool, sealer, settings.FromConfig(cfg))
	if err != nil {
		return err
	}
	if err := store.Load(ctx); err != nil {
		return err
	}
	authSvc := auth.New(pool, sealer, store, cfg)
	store.CheckProvider = authSvc.CheckProvider
	appsSvc := &apps.Service{Pool: pool, Sealer: sealer, Config: store}
	gh := &github.Service{
		Pool: pool, Sealer: sealer, Config: func() *config.GitHub { return store.Get().GitHubApp },
		WebURL: "https://github.com", APIURL: "https://api.github.com",
	}
	appsSvc.RepoAccess = gh.RepoAccess
	engine := &rollout.Engine{Pool: pool, Apps: appsSvc, DataDir: cfg.DataDir, GitHubSource: gh.CloneSource}
	if err := appsSvc.EnsureNodes(ctx, cfg.BootstrapNodes); err != nil {
		return err
	}
	handler, err := api.New(api.Deps{
		DB: pool, Settings: store, Auth: authSvc, Apps: appsSvc, Rollout: engine, GitHub: gh, Logs: applogs.NewHub(),
		RouterToken: cfg.RouterToken, Dist: web.Dist(), CLIDir: cfg.CLIDir,
	})
	if err != nil {
		return err
	}
	if len(store.Get().Login.Providers) == 0 {
		slog.Warn("nobody can sign in: there is no login provider")
	}
	slog.Info("harbour-control listening", "addr", cfg.Addr, "url", store.Get().General.PublicURL)
	if store.Get().Builds.Registry == "" {
		slog.Warn("nothing can be built: there is no image registry")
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
