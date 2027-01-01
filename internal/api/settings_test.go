package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/settings"
	"github.com/hhhug000/harbour/internal/settings/settingstest"
)

func TestSettings(t *testing.T) {
	e := newEnv(t, "main:sub-boss")
	ctx := context.Background()
	b := e.browser()
	b.signIn("main", "boss")
	view := func() (v settings.View) {
		t.Helper()
		b.want(200, "GET", "/api/settings", "", &v)
		return v
	}
	save := func(want int, section string, value any) {
		t.Helper()
		raw, _ := json.Marshal(value)
		var out any
		status := b.send("PUT", "/api/settings/"+section, e.url, string(raw), nil)
		if status != want {
			t.Fatalf("saving %s: %d, want %d (%v)", section, status, want, out)
		}
	}

	// Secrets are never shown, are stored encrypted and survive a round trip.
	v := view()
	v.Builds.Registry, v.Builds.RegistryPassword = "registry.test/team", "hunter2"
	save(204, "builds", v.Builds)
	v = view()
	if v.Builds.RegistryPassword != settings.Mask || v.Login.Providers[0].ClientSecret != settings.Mask || len(v.Saved) != 1 {
		t.Fatalf("%+v", v)
	}
	v.Builds.MemoryMB = 4096
	save(204, "builds", v.Builds)
	if got := e.store.Get().Builds; got.RegistryPassword != "hunter2" || got.MemoryMB != 4096 {
		t.Fatalf("%+v", got)
	}
	var stored []byte
	if err := e.pool.QueryRow(ctx, `SELECT value_enc FROM settings WHERE section = 'builds'`).Scan(&stored); err != nil || strings.Contains(string(stored), "hunter2") {
		t.Fatalf("not encrypted: %v", err)
	}
	// A saved secret is not sent to another server.
	v.Builds.RegistryURL = "http://evil.test"
	save(400, "builds", v.Builds)
	v.Builds.RegistryURL = ""
	v.Builds.Registry = "evil.test"
	save(400, "builds", v.Builds)

	// A restart reads the saved values.
	sealer, _ := crypto.NewSealer(make([]byte, 32))
	again := settingstest.Store(t, e.pool, sealer, e.url, nil)
	if err := again.Load(ctx); err != nil || again.Get().Builds.RegistryPassword != "hunter2" {
		t.Fatalf("after a restart: %v", err)
	}

	// Every other section is kept as well.
	v = view()
	v.Rollout.DrainSeconds, v.Limits.MemoryMB, v.Scaling.MaxCopies = 7, 300, 9
	save(204, "rollout", v.Rollout)
	save(204, "limits", v.Limits)
	save(204, "scaling", v.Scaling)
	if got := view(); got.Rollout != v.Rollout || got.Limits != v.Limits || got.Scaling != v.Scaling {
		t.Fatalf("%+v", got)
	}
	v.Scaling.MinCopies = 10
	save(400, "scaling", v.Scaling)

	// Mistakes are refused.
	bad := v.Rollout
	bad.Strategy = "yolo"
	save(400, "rollout", bad)
	save(400, "rollout", map[string]any{"unknown": 1})
	save(404, "nope", map[string]any{})
	save(400, "github", settings.GitHub{AppID: "1"})

	// Nobody can lock themselves out of the dashboard.
	login := view().Login
	login.Providers = login.Providers[1:]
	save(409, "login", login)
	login = view().Login
	login.Providers[0].Issuer, login.Providers[0].ClientSecret = "http://127.0.0.1:1", "x"
	save(400, "login", login)
	login = view().Login
	login.OpenSignup, login.Providers[0].Name = true, "Renamed"
	save(204, "login", login)
	var shown []struct{ Name string }
	b.want(200, "GET", "/api/auth/providers", "", &shown)
	if shown[0].Name != "Renamed" {
		t.Fatalf("%+v", shown)
	}
	if got := e.browser().signIn("main", "eve"); got != "/" {
		t.Fatalf("sign-up was opened, but eve landed on %s", got)
	}

	// Moving the domain moves the apps, and names in use are refused.
	if _, err := e.pool.Exec(ctx, `INSERT INTO apps (owner_user_id, name, subdomain, zone, source_type) SELECT id, 'Blog', 'blog', 'apps.test', 'zip' FROM users LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	general := view().General
	general.Routes = []settings.Route{{Host: "blog.apps.test", Target: "http://10.0.0.1:80"}}
	save(409, "general", general)
	general.Routes, general.AppsDomain = nil, "new.test"
	save(204, "general", general)
	var host string
	if err := e.pool.QueryRow(ctx, `SELECT hostname FROM apps`).Scan(&host); err != nil || host != "blog.new.test" {
		t.Fatalf("%s %v", host, err)
	}

	// The address from the stack keeps working after a wrong one is saved.
	general = view().General
	general.PublicURL = "http://typo.localhost"
	save(204, "general", general)
	if got := view().General.PublicURL; got != "http://typo.localhost" {
		t.Fatal(got)
	}
	b.want(204, "DELETE", "/api/settings/general", e.url, nil)
	if got := e.store.Get().General; got.PublicURL != e.url || got.AppsDomain != "apps.test" {
		t.Fatalf("reset: %+v", got)
	}
	if err := e.pool.QueryRow(ctx, `SELECT hostname FROM apps`).Scan(&host); err != nil || host != "blog.apps.test" {
		t.Fatalf("reset left the app at %s (%v)", host, err)
	}

	eve := e.browser()
	eve.signIn("main", "eve")
	eve.want(http.StatusForbidden, "GET", "/api/settings", "", nil)
	if got := eve.send("PUT", "/api/settings/limits", e.url, "{}", nil); got != 403 {
		t.Fatalf("eve changed the settings: %d", got)
	}
}
