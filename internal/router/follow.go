package router

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
)

func parseTable(r agentapi.Routes) (Table, error) {
	t := Table{}
	for host, ups := range r.Hosts {
		for _, raw := range ups {
			u, err := url.Parse(raw)
			if err != nil || u.Host == "" {
				return nil, fmt.Errorf("invalid upstream %q for %s", raw, host)
			}
			t[host] = append(t[host], u)
		}
	}
	return t, nil
}

// Follow keeps the table equal to the control plane's routes. A copy on disk
// lets the router start and keep serving while the control plane is away.
func (r *Router) Follow(ctx context.Context, control *url.URL, token, dataDir string) {
	file := filepath.Join(dataDir, "routes.json")
	var current agentapi.Routes
	if raw, err := os.ReadFile(file); err == nil && json.Unmarshal(raw, &current) == nil {
		if t, err := parseTable(current); err == nil {
			r.Store(t)
			slog.Info("loaded saved routes", "hosts", len(t))
		}
	}
	failing := false
	for ctx.Err() == nil {
		next, err := fetchRoutes(ctx, control, token, current.Version)
		var t Table
		if err == nil {
			t, err = parseTable(next)
		}
		if err != nil {
			if !failing && ctx.Err() == nil {
				slog.Warn("cannot reach the control plane; keeping the current routes", "error", err)
			}
			failing = true
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		failing = false
		if next.Version == current.Version {
			continue
		}
		r.Store(t)
		current = next
		slog.Info("routes updated", "hosts", len(t))
		if err := save(file, next); err != nil {
			slog.Error("cannot save routes", "error", err)
		}
	}
}

func save(file string, r agentapi.Routes) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.WriteFile(file+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

func fetchRoutes(ctx context.Context, control *url.URL, token, version string) (r agentapi.Routes, err error) {
	ctx, cancel := context.WithTimeout(ctx, agentapi.PollTimeout+10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, control.String()+"/router/v1/routes?version="+url.QueryEscape(version), nil)
	if err != nil {
		return r, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return r, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return r, fmt.Errorf("control plane answered %s", res.Status)
	}
	return r, json.NewDecoder(res.Body).Decode(&r)
}
