package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/hhhug000/harbour/internal/config"
	"golang.org/x/oauth2"
)

// Identity is what a provider tells us about the person signing in.
type Identity struct {
	Provider      string
	Subject       string
	Name          string
	Email         string
	EmailVerified bool
}

type provider struct {
	cfg    config.Provider
	client *http.Client

	mu   sync.Mutex
	oidc *oidc.Provider // discovered on first use, so an outage cannot stop startup
}

// newHTTPClient builds the client used to talk to providers. In a container
// "localhost" is the container itself, so local tests name a gateway that
// leads to the developer's machine.
func newHTTPClient(localGateway string) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if localGateway != "" {
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err == nil && (host == "localhost" || host == "127.0.0.1" || strings.HasSuffix(host, ".localhost")) {
				address = net.JoinHostPort(localGateway, port)
			}
			return dialer.DialContext(ctx, network, address)
		}
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: transport}
}

func (p *provider) discover() (*oidc.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.oidc == nil {
		// go-oidc keeps this context for later key fetches, so it must not
		// belong to a request.
		op, err := oidc.NewProvider(oidc.ClientContext(context.Background(), p.client), p.cfg.Issuer)
		if err != nil {
			return nil, err
		}
		p.oidc = op
	}
	return p.oidc, nil
}

func (p *provider) oauth(f flow) (*oauth2.Config, error) {
	c := &oauth2.Config{
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		Scopes:       p.cfg.Scopes,
		RedirectURL:  f.Base + "/auth/callback/" + p.cfg.Key,
		Endpoint:     oauth2.Endpoint{AuthURL: p.cfg.AuthURL, TokenURL: p.cfg.TokenURL},
	}
	if p.cfg.Issuer != "" {
		op, err := p.discover()
		if err != nil {
			return nil, err
		}
		c.Endpoint = op.Endpoint()
	}
	return c, nil
}

func (p *provider) authURL(f flow) (string, error) {
	c, err := p.oauth(f)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.Verifier)}
	if p.cfg.Issuer != "" {
		opts = append(opts, oidc.Nonce(f.Nonce))
	}
	return c.AuthCodeURL(f.State, opts...), nil
}

// identify trades the code for the caller's identity. Provider tokens are
// then dropped: nothing after login needs them.
func (p *provider) identify(ctx context.Context, code string, f flow) (Identity, error) {
	c, err := p.oauth(f)
	if err != nil {
		return Identity{}, err
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, p.client)
	token, err := c.Exchange(ctx, code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		return Identity{}, fmt.Errorf("code exchange: %w", err)
	}
	if p.cfg.Issuer != "" {
		return p.fromIDToken(ctx, token, f.Nonce)
	}
	return p.fromUserinfo(ctx, c.Client(ctx, token))
}

type claims struct {
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
	Email             string `json:"email"`
	EmailVerified     any    `json:"email_verified"` // some providers send "true"
}

func (p *provider) fromIDToken(ctx context.Context, token *oauth2.Token, nonce string) (Identity, error) {
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return Identity{}, errors.New("provider returned no id_token")
	}
	op, err := p.discover()
	if err != nil {
		return Identity{}, err
	}
	idToken, err := op.Verifier(&oidc.Config{ClientID: p.cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return Identity{}, err
	}
	if idToken.Nonce != nonce {
		return Identity{}, errors.New("id_token nonce does not match")
	}
	var cl claims
	if err := idToken.Claims(&cl); err != nil {
		return Identity{}, err
	}
	if cl.Email == "" { // some providers only put profile data in userinfo
		if info, err := op.UserInfo(ctx, oauth2.StaticTokenSource(token)); err == nil && info.Subject == idToken.Subject {
			if err := info.Claims(&cl); err != nil {
				return Identity{}, err
			}
		}
	}
	return Identity{
		Provider:      p.cfg.Key,
		Subject:       idToken.Subject,
		Name:          firstNonEmpty(cl.Name, cl.PreferredUsername, cl.Email, idToken.Subject),
		Email:         cl.Email,
		EmailVerified: cl.EmailVerified == true || cl.EmailVerified == "true",
	}, nil
}

func (p *provider) fromUserinfo(ctx context.Context, client *http.Client) (Identity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.UserinfoURL, nil)
	if err != nil {
		return Identity{}, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return Identity{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Identity{}, fmt.Errorf("userinfo: %s", res.Status)
	}
	dec := json.NewDecoder(io.LimitReader(res.Body, 1<<20))
	dec.UseNumber() // numeric IDs must not become floats
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		return Identity{}, fmt.Errorf("userinfo: %w", err)
	}
	field := func(name string) string {
		switch v := body[name].(type) {
		case string:
			return v
		case json.Number:
			return v.String()
		}
		return ""
	}
	subject := field(p.cfg.SubjectField)
	if subject == "" {
		return Identity{}, fmt.Errorf("userinfo has no %q", p.cfg.SubjectField)
	}
	email := field(p.cfg.EmailField)
	return Identity{ // plain OAuth 2.0 cannot vouch for an email address
		Provider: p.cfg.Key,
		Subject:  subject,
		Name:     firstNonEmpty(field(p.cfg.NameField), field("login"), field("username"), email, subject),
		Email:    email,
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
