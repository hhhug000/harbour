// Package api serves the dashboard and its JSON API.
package api

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hhhug000/harbour/internal/applogs"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/github"
	"github.com/hhhug000/harbour/internal/health"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/hhhug000/harbour/internal/settings"
)

// Pinger is the part of pgxpool.Pool that readiness needs.
type Pinger interface{ Ping(context.Context) error }

// Only the router can reach this service, over a private Docker network, so
// forwarding headers from private addresses are NPM's.
var trustedProxies = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128", "fc00::/7"}

// Deps are the services behind the API.
type Deps struct {
	DB          Pinger
	Settings    *settings.Store
	Auth        *auth.Service
	Apps        *apps.Service
	Rollout     *rollout.Engine
	GitHub      *github.Service
	Logs        *applogs.Hub
	RouterToken string
	Dist        fs.FS
	CLIDir      string // the harbour command for every system, or empty
}

func New(d Deps) (http.Handler, error) {
	index, err := fs.ReadFile(d.Dist, "index.html")
	if err != nil {
		slog.Warn("frontend is not built; serving the API only")
	}
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	if err := r.SetTrustedProxies(trustedProxies); err != nil {
		return nil, err
	}
	r.Use(accessLog, gin.Recovery(), securityHeaders)

	r.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "ok\n") })
	r.GET("/readyz", gin.WrapH(health.Handler(d.DB.Ping)))
	r.GET("/api/status", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
		defer cancel()
		if err := d.DB.Ping(ctx); err != nil {
			slog.Error("database ping failed", "error", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"database": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"database": "ok"})
	})
	h := &authHandler{svc: d.Auth, settings: d.Settings}
	api := r.Group("/api", noStore, h.sameOrigin)
	user := h.register(r, api)
	(&appHandler{d, h}).register(user)
	(&adminHandler{d}).register(user.Group("", dashboardOnly, requireAdmin))
	(&githubHandler{d, h}).register(r, user.Group("", dashboardOnly))
	(&machineHandler{d}).register(r)
	(&cliHandler{d.CLIDir, h}).register(r)
	r.NoRoute(spa(d.Dist, index))
	return r, nil
}

// spa serves built files, and index.html for client-side routes.
func spa(dist fs.FS, index []byte) gin.HandlerFunc {
	files := http.FileServerFS(dist)
	return func(c *gin.Context) {
		p := strings.TrimPrefix(path.Clean(c.Request.URL.Path), "/")
		isAPI := p == "api" || strings.HasPrefix(p, "api/")
		if isAPI || (c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		isAsset := strings.HasPrefix(p, "assets/")
		if info, err := fs.Stat(dist, p); err == nil && !info.IsDir() && p != "index.html" {
			if isAsset { // file names contain a content hash
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			}
			c.Status(http.StatusOK) // gin presets 404 in NoRoute
			files.ServeHTTP(c.Writer, c.Request)
			return
		}
		if isAsset || index == nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", index)
	}
}

func securityHeaders(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; "+
		"img-src 'self' data: https:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	c.Next()
}

func accessLog(c *gin.Context) {
	start := time.Now()
	c.Next()
	p := c.Request.URL.Path // never the query: OAuth callbacks carry codes there
	if p == "/healthz" || p == "/readyz" || (c.Writer.Status() < 400 && (strings.HasPrefix(p, "/agent/") || strings.HasPrefix(p, "/router/"))) {
		return
	}
	slog.Info("request", "method", c.Request.Method, "path", p,
		"status", c.Writer.Status(), "duration", time.Since(start).Round(time.Microsecond))
}
