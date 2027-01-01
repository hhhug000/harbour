// Package settings holds everything an administrator can change while Harbour
// runs. The stack's environment provides the initial values; a section saved
// in the admin panel replaces them.
package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Mask stands in for a saved secret. Sending it back keeps the secret.
const Mask = "••••••••"

type Settings struct {
	General General `json:"general"`
	Login   Login   `json:"login"`
	Rollout Rollout `json:"rollout"`
	Builds  Builds  `json:"builds"`
	Limits  Limits  `json:"limits"`
	Scaling Scaling `json:"scaling"`
	GitHub  GitHub  `json:"github"`
}

type General struct {
	PublicURL      string   `json:"publicUrl"`
	AppsDomain     string   `json:"appsDomain"`
	TrustedProxies []string `json:"trustedProxies"` // empty: what the router's stack says
	Routes         []Route  `json:"routes"`
	Screenshots    bool     `json:"screenshots"` // of every project's front page
}

// Route sends a hostname to a fixed address, such as the image registry.
type Route struct {
	Host   string `json:"host"`
	Target string `json:"target"`
}

type Login struct {
	OpenSignup  bool              `json:"openSignup"`
	SessionDays int               `json:"sessionDays"`
	IdleDays    int               `json:"idleDays"`
	CLIDays     int               `json:"cliDays"` // the harbour command, without using it
	Providers   []config.Provider `json:"providers"`
}

type Rollout struct {
	Strategy       string `json:"strategy"`
	SoakSeconds    int    `json:"soakSeconds"`
	FailurePolicy  string `json:"failurePolicy"`
	DrainSeconds   int    `json:"drainSeconds"`
	OfflineSeconds int    `json:"offlineSeconds"`
}

type Builds struct {
	Registry         string   `json:"registry"`
	RegistryUsername string   `json:"registryUsername"`
	RegistryPassword string   `json:"registryPassword"`
	RegistryURL      string   `json:"registryUrl"`  // where the control plane reaches it; empty: https://<registry>
	KeepVersions     int      `json:"keepVersions"` // images per project to run again
	MemoryMB         int64    `json:"memoryMb"`
	CPUMillis        int64    `json:"cpuMillis"`
	PIDs             int64    `json:"pids"`
	TimeoutMinutes   int      `json:"timeoutMinutes"`
	MaxUploadMB      int64    `json:"maxUploadMb"`
	MaxSourceMB      int64    `json:"maxSourceMb"`
	MaxSourceFiles   int      `json:"maxSourceFiles"`
	AllowPrivate     []string `json:"allowPrivate"`
}

// Limits apply to every project without an override of its own.
type Limits struct {
	MemoryMB      int `json:"memoryMb"`
	CPUMillis     int `json:"cpuMillis"`
	PIDs          int `json:"pids"`
	HealthTimeout int `json:"healthTimeout"`
	LogMB         int `json:"logMb"`
}

// Scaling says when Harbour changes the number of copies of a project and
// their limits, and how far it may go.
type Scaling struct {
	Enabled       bool `json:"enabled"` // follow the load
	MinCopies     int  `json:"minCopies"`
	MaxCopies     int  `json:"maxCopies"`   // 0: one per server
	MaxMemoryMB   int  `json:"maxMemoryMb"` // per copy
	MaxCPUMillis  int  `json:"maxCpuMillis"`
	CPUPercent    int  `json:"cpuPercent"` // of the limit, before scaling up
	MemoryPercent int  `json:"memoryPercent"`
	UpSeconds     int  `json:"upSeconds"` // how long it must be busy
	DownSeconds   int  `json:"downSeconds"`
}

type GitHub struct {
	AppID         string `json:"appId"`
	Slug          string `json:"slug"`
	ClientID      string `json:"clientId"`
	ClientSecret  string `json:"clientSecret"`
	WebhookSecret string `json:"webhookSecret"`
	PrivateKey    string `json:"privateKey"` // PEM
}

// FromConfig turns the stack's environment into the initial settings.
func FromConfig(c config.Control) Settings {
	s := Settings{
		General: General{AppsDomain: c.AppsDomain, TrustedProxies: []string{}, Routes: []Route{}, Screenshots: true},
		Login:   Login{OpenSignup: c.OpenSignup, SessionDays: 30, IdleDays: 7, CLIDays: 90, Providers: c.Providers},
		Rollout: Rollout{Strategy: "sequential", SoakSeconds: 300, FailurePolicy: "rollback", DrainSeconds: 10, OfflineSeconds: 90},
		Builds: Builds{
			Registry: c.Registry.Prefix, RegistryUsername: c.Registry.Username, RegistryPassword: c.Registry.Password,
			RegistryURL: c.Registry.URL, KeepVersions: 5,
			MemoryMB: c.Build.MemoryMB, CPUMillis: c.Build.CPUMillis, PIDs: c.Build.PIDs, TimeoutMinutes: c.Build.TimeoutMinutes,
			MaxUploadMB: c.MaxUploadBytes >> 20, MaxSourceMB: 1024, MaxSourceFiles: 50_000, AllowPrivate: []string{},
		},
		Limits: Limits{MemoryMB: 512, CPUMillis: 1000, PIDs: 512, HealthTimeout: 60, LogMB: 30},
		Scaling: Scaling{Enabled: true, MinCopies: 1, MaxMemoryMB: 1024, MaxCPUMillis: 2000,
			CPUPercent: 75, MemoryPercent: 85, UpSeconds: 60, DownSeconds: 300},
	}
	if c.PublicURL != nil {
		s.General.PublicURL = c.PublicURL.String()
	}
	for _, p := range c.GitAllowPrivate {
		s.Builds.AllowPrivate = append(s.Builds.AllowPrivate, p.String())
	}
	if g := c.GitHub; g != nil {
		s.GitHub = GitHub{g.AppID, g.Slug, g.ClientID, g.ClientSecret, g.WebhookSecret, g.PrivateKeyPEM}
	}
	return s
}

// Current is a validated snapshot with the parsed forms services need.
// It is shared, so nobody may modify it.
type Current struct {
	Settings
	PublicURL    *url.URL
	AllowPrivate []netip.Prefix
	GitHubApp    *config.GitHub // nil when not set up
}

type Store struct {
	pool     *pgxpool.Pool
	sealer   *crypto.Sealer
	defaults Settings
	current  atomic.Pointer[Current]
	mu       sync.Mutex // one save at a time
	// CheckProvider contacts a login provider before it is saved.
	CheckProvider func(ctx context.Context, p config.Provider) error
}

// NewStore validates the initial settings. Call Load to apply saved ones.
func NewStore(pool *pgxpool.Pool, sealer *crypto.Sealer, defaults Settings) (*Store, error) {
	s := &Store{pool: pool, sealer: sealer, defaults: defaults}
	cur, err := parse(defaults)
	if err != nil {
		return nil, err
	}
	s.current.Store(cur)
	return s, nil
}

func (s *Store) Get() *Current { return s.current.Load() }

// InitialURL is the dashboard address in the stack. It keeps working after a
// change in the panel, so a mistake there cannot lock everyone out.
func (s *Store) InitialURL() string { return s.defaults.General.PublicURL }

func sealContext(section string) string { return "settings.value_enc:" + section }

// Load reads the saved sections.
func (s *Store) Load(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(ctx)
}

func (s *Store) load(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT section, value_enc FROM settings`)
	if err != nil {
		return err
	}
	next := s.defaults
	var section string
	var sealed []byte
	if _, err := pgx.ForEachRow(rows, []any{&section, &sealed}, func() error {
		plain, err := s.sealer.Open(sealed, sealContext(section))
		if err != nil {
			return fmt.Errorf("settings section %s: %w (was HARBOUR_MASTER_KEY changed?)", section, err)
		}
		target := next.section(section)
		if target == nil {
			return nil // from a newer version
		}
		return json.Unmarshal(plain, target)
	}); err != nil {
		return err
	}
	cur, err := parse(next)
	if err != nil {
		return fmt.Errorf("saved settings: %w (undo with: harbour reset-settings <section>)", err)
	}
	// The apps domain may have changed here or in the stack.
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return moveDomain(ctx, tx, cur) }); err != nil {
		return fmt.Errorf("apps domain: %w", err)
	}
	s.current.Store(cur)
	return nil
}

func (s *Settings) section(name string) any {
	switch name {
	case "general":
		return &s.General
	case "login":
		return &s.Login
	case "rollout":
		return &s.Rollout
	case "builds":
		return &s.Builds
	case "limits":
		return &s.Limits
	case "scaling":
		return &s.Scaling
	case "github":
		return &s.GitHub
	}
	return nil
}

func (s *Settings) secrets() []*string {
	out := []*string{&s.Builds.RegistryPassword, &s.GitHub.ClientSecret, &s.GitHub.WebhookSecret, &s.GitHub.PrivateKey}
	for i := range s.Login.Providers {
		out = append(out, &s.Login.Providers[i].ClientSecret)
	}
	return out
}

func clone(s Settings) Settings {
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err) // plain data always encodes
	}
	var out Settings
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

// View is what the admin panel sees: no secrets.
type View struct {
	Settings
	Saved []string `json:"saved"` // sections that no longer follow the stack
}

func (s *Store) View(ctx context.Context) (View, error) {
	v := View{Settings: clone(s.Get().Settings)}
	for _, secret := range v.secrets() {
		if *secret != "" {
			*secret = Mask
		}
	}
	rows, err := s.pool.Query(ctx, `SELECT section FROM settings ORDER BY 1`)
	if err != nil {
		return v, err
	}
	v.Saved, err = pgx.AppendRows([]string{}, rows, pgx.RowTo[string])
	return v, err
}

// Save replaces one section. The change applies at once.
func (s *Store) Save(ctx context.Context, userID, section string, raw []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.Get()
	next := clone(old.Settings)
	target := next.section(section)
	if target == nil {
		return apperr.NotFound
	}
	// Decode into an empty value: lists must not merge with the old ones.
	var empty Settings
	fresh := empty.section(section)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(fresh); err != nil {
		return apperr.Invalid("these settings are not valid: %v", err)
	}
	if err := keepSecrets(&empty, &old.Settings); err != nil {
		return err
	}
	reflect.ValueOf(target).Elem().Set(reflect.ValueOf(fresh).Elem())
	cur, err := parse(next)
	if err != nil {
		return apperr.Invalid("%v", err)
	}
	if section == "login" {
		if err := s.checkLogin(ctx, userID, old, cur); err != nil {
			return err
		}
	}
	plain, err := json.Marshal(cur.section(section))
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if section == "general" {
			if err := moveDomain(ctx, tx, cur); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO settings (section, value_enc, updated_by) VALUES ($1, $2, $3)
			ON CONFLICT (section) DO UPDATE SET value_enc = excluded.value_enc, updated_by = excluded.updated_by, updated_at = now()`,
			section, s.sealer.Seal(plain, sealContext(section)), userID)
		return err
	})
	if err != nil {
		return err
	}
	s.current.Store(cur)
	return nil
}

// keepSecrets replaces masks with the saved secrets. A secret is never kept
// for a different server: that would send it to whoever runs the new one.
func keepSecrets(next, old *Settings) error {
	var err error
	keep := func(n *string, o string, sameServer bool, what string) {
		if *n == Mask {
			if !sameServer {
				err = apperr.Invalid("enter the %s again: it belongs to a different server", what)
			}
			*n = o
		}
	}
	host := func(prefix string) string {
		h, _, _ := strings.Cut(strings.TrimSpace(prefix), "/")
		return strings.ToLower(h)
	}
	keep(&next.Builds.RegistryPassword, old.Builds.RegistryPassword, host(next.Builds.Registry) == host(old.Builds.Registry) && sameURL(next.Builds.RegistryURL, old.Builds.RegistryURL), "registry password")
	keep(&next.GitHub.ClientSecret, old.GitHub.ClientSecret, true, "")
	keep(&next.GitHub.WebhookSecret, old.GitHub.WebhookSecret, true, "")
	keep(&next.GitHub.PrivateKey, old.GitHub.PrivateKey, true, "")
	for i := range next.Login.Providers {
		p := &next.Login.Providers[i]
		var before config.Provider
		for _, o := range old.Login.Providers {
			if o.Key == p.Key {
				before = o
			}
		}
		keep(&p.ClientSecret, before.ClientSecret, sameProvider(before, *p), "client secret of "+p.Name)
	}
	return err
}

func sameURL(a, b string) bool {
	return a == b || strings.TrimSuffix(strings.TrimSpace(a), "/") == strings.TrimSuffix(b, "/")
}

func sameProvider(a, b config.Provider) bool {
	return a.Key == b.Key && strings.TrimSpace(a.Issuer) == strings.TrimSpace(b.Issuer) && strings.TrimSpace(a.TokenURL) == strings.TrimSpace(b.TokenURL)
}

// checkLogin refuses changes that would lock the administrator out.
func (s *Store) checkLogin(ctx context.Context, userID string, old, next *Current) error {
	unchanged := []string{}
	for _, p := range next.Login.Providers {
		if slices.ContainsFunc(old.Login.Providers, func(o config.Provider) bool { return sameProvider(o, p) }) {
			unchanged = append(unchanged, p.Key)
		} else if s.CheckProvider != nil {
			if err := s.CheckProvider(ctx, p); err != nil {
				return apperr.Invalid("Harbour cannot use %s: %v", p.Name, err)
			}
		}
	}
	var canReturn bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM oauth_identities WHERE user_id = $1 AND provider = ANY($2))`, userID, unchanged).Scan(&canReturn); err != nil {
		return err
	}
	if !canReturn {
		return apperr.Conflict("you could no longer sign in this way: first add the new provider, then link it under Account, then remove the old one")
	}
	return nil
}

// moveDomain keeps apps and permissions together when the domain changes.
func moveDomain(ctx context.Context, tx pgx.Tx, next *Current) error {
	for _, r := range append([]Route{{Host: next.PublicURL.Hostname()}}, next.General.Routes...) {
		var name string
		err := tx.QueryRow(ctx, `SELECT name FROM apps WHERE subdomain || '.' || $2 = $1`, r.Host, next.General.AppsDomain).Scan(&name)
		if err == nil {
			return apperr.Conflict("%s is the address of the project %s", r.Host, name)
		}
		if err != pgx.ErrNoRows {
			return err
		}
	}
	for _, table := range []string{"apps", "domain_acls"} {
		if _, err := tx.Exec(ctx, `UPDATE `+table+` SET zone = $1 WHERE zone <> $1`, next.General.AppsDomain); err != nil {
			return err
		}
	}
	return nil
}

// Reset returns a section to the values from the stack.
func (s *Store) Reset(ctx context.Context, userID, section string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var probe Settings
	if probe.section(section) == nil {
		return apperr.NotFound
	}
	if section == "login" {
		next := clone(s.Get().Settings)
		next.Login = clone(s.defaults).Login
		cur, err := parse(next)
		if err != nil {
			return err
		}
		if err := s.checkLogin(ctx, userID, s.Get(), cur); err != nil {
			return err
		}
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM settings WHERE section = $1`, section); err != nil {
		return err
	}
	return s.load(ctx)
}

func (c *Current) SessionLifetime() time.Duration {
	return time.Duration(c.Login.SessionDays) * 24 * time.Hour
}
func (c *Current) SessionIdle() time.Duration {
	return time.Duration(c.Login.IdleDays) * 24 * time.Hour
}

// CLIIdle is how long the harbour command stays signed in without being used.
func (c *Current) CLIIdle() time.Duration {
	return time.Duration(c.Login.CLIDays) * 24 * time.Hour
}
