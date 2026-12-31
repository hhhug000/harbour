// Package auth signs people in through OAuth 2.0 / OIDC and keeps sessions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"sync"
	"time"

	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/settings"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"
)

const (
	FlowLifetime = 10 * time.Minute
	flowContext  = "login-flow"
)

var (
	ErrUnknownProvider = errors.New("unknown login provider")
	ErrBadFlow         = errors.New("login request expired or does not match")
	ErrNoSession       = errors.New("not signed in")
	ErrSignupClosed    = errors.New("no account for this identity and sign-up is closed")
	ErrDisabled        = errors.New("account is disabled")
	ErrIdentityInUse   = errors.New("identity belongs to another account")
	ErrLastIdentity    = errors.New("cannot remove the only way to sign in")
	ErrNotFound        = errors.New("not found")
)

type Service struct {
	pool           *pgxpool.Pool
	sealer         *crypto.Sealer
	settings       *settings.Store
	client         *http.Client
	bootstrapAdmin string
	firstIsAdmin   bool

	mu        sync.Mutex
	providers map[string]*provider // reused until their settings change
}

type ProviderInfo struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

func New(pool *pgxpool.Pool, sealer *crypto.Sealer, store *settings.Store, cfg config.Control) *Service {
	return &Service{
		pool: pool, sealer: sealer, settings: store, client: newHTTPClient(cfg.LocalGateway), providers: map[string]*provider{},
		bootstrapAdmin: cfg.BootstrapAdmin, firstIsAdmin: cfg.FirstUserIsAdmin,
	}
}

func (s *Service) Providers() []ProviderInfo {
	list := []ProviderInfo{}
	for _, p := range s.settings.Get().Login.Providers {
		list = append(list, ProviderInfo{p.Key, p.Name})
	}
	return list
}

// provider returns the provider as it is set up now, or nil.
func (s *Service) provider(key string) *provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cfg := range s.settings.Get().Login.Providers {
		if cfg.Key != key {
			continue
		}
		if p := s.providers[key]; p != nil && reflect.DeepEqual(p.cfg, cfg) {
			return p
		}
		p := &provider{cfg: cfg, client: s.client}
		s.providers[key] = p
		return p
	}
	return nil
}

// CheckProvider confirms that a provider answers.
func (s *Service) CheckProvider(_ context.Context, cfg config.Provider) error {
	if cfg.Issuer == "" {
		return nil // plain OAuth 2.0 has nothing to discover
	}
	_, err := (&provider{cfg: cfg, client: s.client}).discover()
	return err
}

// flow travels in an encrypted cookie between the redirect and the callback.
type flow struct {
	Provider string
	State    string
	Base     string // the dashboard address the browser uses
	Nonce    string
	Verifier string
	LinkUser string // set when adding a login method to this account
	Expires  time.Time
}

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b) // never returns an error since Go 1.24
	return base64.RawURLEncoding.EncodeToString(b)
}

// Begin returns the provider URL to visit and the flow cookie's value.
func (s *Service) Begin(providerKey, linkUser, base string) (location, cookie string, err error) {
	p := s.provider(providerKey)
	if p == nil {
		return "", "", ErrUnknownProvider
	}
	f := flow{
		Provider: providerKey, Base: base, State: randomToken(), Nonce: randomToken(), Verifier: oauth2.GenerateVerifier(),
		LinkUser: linkUser, Expires: time.Now().Add(FlowLifetime),
	}
	if location, err = p.authURL(f); err != nil {
		return "", "", err
	}
	plain, err := json.Marshal(f)
	if err != nil {
		return "", "", err
	}
	return location, base64.RawURLEncoding.EncodeToString(s.sealer.Seal(plain, flowContext)), nil
}

// Finish handles the provider's callback. currentUser is the signed-in user,
// if any. It returns the user to start a session for, and whether this was a
// link to an existing account, which needs no new session.
func (s *Service) Finish(ctx context.Context, providerKey, cookie string, query url.Values, currentUser string) (userID string, linked bool, err error) {
	f, err := s.openFlow(cookie)
	if err != nil || f.Provider != providerKey ||
		subtle.ConstantTimeCompare([]byte(f.State), []byte(query.Get("state"))) != 1 {
		return "", false, ErrBadFlow
	}
	if f.LinkUser != "" && f.LinkUser != currentUser {
		return "", false, ErrBadFlow // signed out or switched account meanwhile
	}
	if e := query.Get("error"); e != "" {
		return "", false, errors.New("provider refused: " + e)
	}
	p := s.provider(providerKey)
	if p == nil {
		return "", false, ErrUnknownProvider
	}
	id, err := p.identify(ctx, query.Get("code"), f)
	if err != nil {
		return "", false, err
	}
	if f.LinkUser != "" {
		return f.LinkUser, true, s.link(ctx, f.LinkUser, id)
	}
	userID, err = s.resolve(ctx, id)
	return userID, false, err
}

func (s *Service) openFlow(cookie string) (flow, error) {
	var f flow
	sealed, err := base64.RawURLEncoding.DecodeString(cookie)
	if err != nil {
		return f, ErrBadFlow
	}
	plain, err := s.sealer.Open(sealed, flowContext)
	if err != nil {
		return f, ErrBadFlow
	}
	if err := json.Unmarshal(plain, &f); err != nil || time.Now().After(f.Expires) {
		return f, ErrBadFlow
	}
	return f, nil
}

func (s *Service) isBootstrapAdmin(id Identity) bool {
	switch s.bootstrapAdmin {
	case "":
		return false
	case id.Provider + ":" + id.Subject:
		return true
	case id.Provider + ":" + id.Email:
		return id.EmailVerified
	}
	return false
}
