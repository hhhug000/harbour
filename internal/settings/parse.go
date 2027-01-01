package settings

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hhhug000/harbour/internal/config"
)

func between[T int | int64](what string, v, low, high T) error {
	if v < low || v > high {
		return fmt.Errorf("%s must be between %d and %d", what, low, high)
	}
	return nil
}

func trimAll(list []string) []string {
	out := []string{}
	for _, v := range list {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// parse normalizes and validates all sections.
func parse(in Settings) (*Current, error) {
	c := &Current{Settings: clone(in)}
	var err error

	g := &c.General
	g.TrustedProxies = trimAll(g.TrustedProxies)
	if c.PublicURL, err = config.ParseBaseURL(strings.TrimSpace(g.PublicURL)); err != nil {
		return nil, fmt.Errorf("the dashboard address %w", err)
	}
	local := config.IsLocalhost(c.PublicURL.Hostname())
	if c.PublicURL.Scheme != "https" && !local {
		return nil, errors.New("the dashboard address must use https")
	}
	g.PublicURL = c.PublicURL.String()
	if g.AppsDomain, err = config.CheckDomain(g.AppsDomain); err != nil {
		return nil, fmt.Errorf("the apps domain %w", err)
	}
	if _, err := config.ParsePrefixes(g.TrustedProxies); err != nil {
		return nil, fmt.Errorf("trusted proxies: %w", err)
	}
	hosts := map[string]bool{c.PublicURL.Hostname(): true}
	if g.Routes == nil {
		g.Routes = []Route{}
	}
	for i := range g.Routes {
		r := &g.Routes[i]
		r.Host = strings.ToLower(strings.TrimSpace(r.Host))
		if r.Host == "" || strings.ContainsAny(r.Host, "/*: ") {
			return nil, fmt.Errorf("fixed route %q: enter a plain host name", r.Host)
		}
		if hosts[r.Host] {
			return nil, fmt.Errorf("fixed route %s is already in use", r.Host)
		}
		hosts[r.Host] = true
		u, err := config.ParseBaseURL(strings.TrimSpace(r.Target))
		if err != nil {
			return nil, fmt.Errorf("the target of %s %w", r.Host, err)
		}
		r.Target = u.String()
	}

	l := &c.Login
	if l.Providers == nil {
		l.Providers = []config.Provider{}
	}
	for i := range l.Providers {
		p := &l.Providers[i]
		if slices.ContainsFunc(l.Providers[:i], func(o config.Provider) bool { return o.Key == p.Key }) {
			return nil, fmt.Errorf("two login providers are called %s", p.Key)
		}
		if err := p.Normalize(local); err != nil {
			return nil, fmt.Errorf("login provider %s: %w", p.Key, err)
		}
	}
	r := &c.Rollout
	if r.Strategy != "sequential" && r.Strategy != "canary" {
		return nil, errors.New("unknown rollout strategy")
	}
	if r.FailurePolicy != "rollback" && r.FailurePolicy != "abort" {
		return nil, errors.New("unknown failure policy")
	}

	b := &c.Builds
	b.Registry = strings.Trim(strings.ToLower(strings.TrimSpace(b.Registry)), "/")
	if strings.Contains(b.Registry, "://") || strings.ContainsAny(b.Registry, " @") {
		return nil, errors.New("the registry must be a host with an optional path, without https://")
	}
	if b.RegistryURL = strings.TrimSpace(b.RegistryURL); b.RegistryURL != "" {
		u, err := config.ParseBaseURL(b.RegistryURL)
		if err != nil {
			return nil, fmt.Errorf("the registry's internal address %w", err)
		}
		b.RegistryURL = u.String()
	}
	b.AllowPrivate = trimAll(b.AllowPrivate)
	if c.AllowPrivate, err = config.ParsePrefixes(b.AllowPrivate); err != nil {
		return nil, fmt.Errorf("private git servers: %w", err)
	}
	m, z := &c.Limits, &c.Scaling
	if err := errors.Join(
		between("session length in days", l.SessionDays, 1, 365),
		between("idle sign-out in days", l.IdleDays, 1, 365),
		between("days the harbour command stays signed in", l.CLIDays, 1, 3650),
		between("canary time", r.SoakSeconds, 0, 86_400),
		between("drain time", r.DrainSeconds, 0, 600),
		between("wait for an offline server", r.OfflineSeconds, 1, 3600),
		between("build memory", b.MemoryMB, 128, 1<<20),
		between("build CPU", b.CPUMillis, 100, 256_000),
		between("build processes", b.PIDs, 64, 1<<20),
		between("build timeout", b.TimeoutMinutes, 1, 1440),
		between("versions to keep", b.KeepVersions, 1, 1000),
		between("upload size", b.MaxUploadMB, 1, 10_240),
		between("source size", b.MaxSourceMB, 1, 102_400),
		between("source files", b.MaxSourceFiles, 1, 5_000_000),
		between("memory", m.MemoryMB, 16, 1<<20),
		between("CPU", m.CPUMillis, 10, 256_000),
		between("processes", m.PIDs, 16, 1<<20),
		between("health timeout", m.HealthTimeout, 1, 1800),
		between("log size", m.LogMB, 3, 10_240),
		between("fewest copies", z.MinCopies, 1, 100),
		between("most copies", z.MaxCopies, 0, 100),
		between("highest memory limit", z.MaxMemoryMB, 16, 1<<20),
		between("highest CPU limit", z.MaxCPUMillis, 10, 256_000),
		between("CPU percentage", z.CPUPercent, 10, 100),
		between("memory percentage", z.MemoryPercent, 10, 100),
		between("time before scaling up", z.UpSeconds, 15, 3600),
		between("time before scaling down", z.DownSeconds, 15, 3600),
	); err != nil {
		return nil, err
	}

	if z.MaxCopies > 0 && z.MinCopies > z.MaxCopies {
		return nil, errors.New("the fewest copies cannot be more than the most copies")
	}

	if c.GitHub != (GitHub{}) {
		h := &c.GitHub
		for _, v := range []*string{&h.AppID, &h.Slug, &h.ClientID, &h.ClientSecret, &h.WebhookSecret, &h.PrivateKey} {
			if *v = strings.TrimSpace(*v); *v == "" {
				return nil, errors.New("fill in every GitHub field, or clear them all to turn GitHub off")
			}
		}
		key, err := config.ParseRSAKey([]byte(h.PrivateKey))
		if err != nil {
			return nil, fmt.Errorf("the GitHub private key %w", err)
		}
		c.GitHubApp = &config.GitHub{AppID: h.AppID, Slug: h.Slug, ClientID: h.ClientID, ClientSecret: h.ClientSecret, WebhookSecret: h.WebhookSecret, PrivateKey: key, PrivateKeyPEM: h.PrivateKey}
	}
	return c, nil
}
