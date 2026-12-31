// Package github links a GitHub App to Harbour accounts: repository picker,
// clone tokens and push webhooks.
package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/config"
	hcrypto "github.com/hhhug000/harbour/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"
)

type Service struct {
	Pool   *pgxpool.Pool
	Sealer *hcrypto.Sealer
	Config func() *config.GitHub // returns nil when GitHub is not set up
	WebURL string                // https://github.com
	APIURL string                // https://api.github.com
}

var client = &http.Client{Timeout: 15 * time.Second}

var (
	ErrBadFlow       = errors.New("GitHub link request expired or does not match")
	errNotConfigured = apperr.Conflict("GitHub is not set up on this Harbour")
	errNotLinked     = apperr.Conflict("link your GitHub account first")
)

func (s *Service) oauth(app *config.GitHub, base string) *oauth2.Config {
	return &oauth2.Config{
		ClientID: app.ClientID, ClientSecret: app.ClientSecret, RedirectURL: base + "/auth/github/callback",
		Endpoint: oauth2.Endpoint{AuthURL: s.WebURL + "/login/oauth/authorize", TokenURL: s.WebURL + "/login/oauth/access_token"},
	}
}

type flow struct {
	State, UserID, Verifier, Base string
	Expires                       time.Time
}

const flowContext = "github-link-flow"

// BeginLink returns the GitHub URL to visit and a cookie value for FinishLink.
func (s *Service) BeginLink(userID, base string) (location, cookie string, err error) {
	app := s.Config()
	if app == nil {
		return "", "", errNotConfigured
	}
	f := flow{State: rand.Text(), UserID: userID, Verifier: oauth2.GenerateVerifier(), Base: base, Expires: time.Now().Add(10 * time.Minute)}
	plain, err := json.Marshal(f)
	if err != nil {
		return "", "", err
	}
	return s.oauth(app, base).AuthCodeURL(f.State, oauth2.S256ChallengeOption(f.Verifier)),
		base64.RawURLEncoding.EncodeToString(s.Sealer.Seal(plain, flowContext)), nil
}

func (s *Service) FinishLink(ctx context.Context, userID, cookie string, q url.Values) error {
	app := s.Config()
	if app == nil {
		return errNotConfigured
	}
	var f flow
	sealed, _ := base64.RawURLEncoding.DecodeString(cookie)
	plain, err := s.Sealer.Open(sealed, flowContext)
	if err != nil || json.Unmarshal(plain, &f) != nil || time.Now().After(f.Expires) || f.UserID != userID ||
		subtle.ConstantTimeCompare([]byte(f.State), []byte(q.Get("state"))) != 1 {
		return ErrBadFlow
	}
	tok, err := s.oauth(app, f.Base).Exchange(context.WithValue(ctx, oauth2.HTTPClient, client), q.Get("code"), oauth2.VerifierOption(f.Verifier))
	if err != nil {
		return fmt.Errorf("code exchange: %w", err)
	}
	var who struct {
		ID    int64
		Login string
	}
	if err := s.api(ctx, http.MethodGet, "/user", "Bearer "+tok.AccessToken, nil, &who); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, unlinkSQL+` AND external_user_id <> $2`, userID, who.ID); err != nil {
			return err
		}
		// Linking the same GitHub account again revives its row, and with it
		// every app that was created through it.
		var id string
		if err := tx.QueryRow(ctx, `
			INSERT INTO git_connectors (user_id, external_user_id, external_login) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, provider, external_user_id)
			DO UPDATE SET external_login = excluded.external_login, linked_at = now(), unlinked_at = NULL
			RETURNING id`, userID, who.ID, who.Login).Scan(&id); err != nil {
			return err
		}
		return s.saveToken(ctx, tx, id, tok)
	})
}

const unlinkSQL = `
	UPDATE git_connectors SET unlinked_at = now(), access_token_enc = NULL, refresh_token_enc = NULL, token_expires_at = NULL
	WHERE user_id = $1 AND unlinked_at IS NULL`

type execer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Service) saveToken(ctx context.Context, db execer, id string, tok *oauth2.Token) error {
	var refresh []byte
	if tok.RefreshToken != "" {
		refresh = s.Sealer.Seal([]byte(tok.RefreshToken), "git_connectors.refresh_token_enc:"+id)
	}
	var expires *time.Time
	if !tok.Expiry.IsZero() {
		expires = &tok.Expiry
	}
	return db.QueryRow(ctx, `
		UPDATE git_connectors SET access_token_enc = $2, refresh_token_enc = $3, token_expires_at = $4
		WHERE id = $1 AND unlinked_at IS NULL RETURNING id`,
		id, s.Sealer.Seal([]byte(tok.AccessToken), "git_connectors.access_token_enc:"+id), refresh, expires).Scan(&id)
}

func (s *Service) Unlink(ctx context.Context, userID string) error {
	_, err := s.Pool.Exec(ctx, unlinkSQL, userID)
	return err
}

type Status struct {
	Configured bool    `json:"configured"`
	Login      *string `json:"login"`
	InstallURL string  `json:"installUrl,omitempty"`
}

func (s *Service) Status(ctx context.Context, userID string) (Status, error) {
	app := s.Config()
	if app == nil {
		return Status{}, nil
	}
	st := Status{Configured: true, InstallURL: s.WebURL + "/apps/" + url.PathEscape(app.Slug) + "/installations/new"}
	err := s.Pool.QueryRow(ctx, `SELECT external_login FROM git_connectors WHERE user_id = $1 AND unlinked_at IS NULL`, userID).Scan(&st.Login)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return st, err
}

// userToken returns a valid token for the user's connector, refreshing it
// under a row lock because GitHub accepts each refresh token once.
func (s *Service) userToken(ctx context.Context, userID string) (id, token string, err error) {
	app := s.Config()
	if app == nil {
		return "", "", errNotConfigured
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var access, refresh []byte
		var expires *time.Time
		err := tx.QueryRow(ctx, `
			SELECT id, access_token_enc, refresh_token_enc, token_expires_at FROM git_connectors
			WHERE user_id = $1 AND unlinked_at IS NULL FOR UPDATE`, userID).Scan(&id, &access, &refresh, &expires)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotLinked
		}
		if err != nil {
			return err
		}
		if expires == nil || time.Until(*expires) > time.Minute {
			plain, err := s.Sealer.Open(access, "git_connectors.access_token_enc:"+id)
			token = string(plain)
			return err
		}
		plain, err := s.Sealer.Open(refresh, "git_connectors.refresh_token_enc:"+id)
		if err != nil {
			return err
		}
		tok, err := s.oauth(app, "").TokenSource(context.WithValue(ctx, oauth2.HTTPClient, client), &oauth2.Token{RefreshToken: string(plain)}).Token()
		if err != nil {
			return apperr.Conflict("GitHub no longer accepts this link; link your account again")
		}
		token = tok.AccessToken
		return s.saveToken(ctx, tx, id, tok)
	})
	return id, token, err
}

type Repo struct {
	ID             int64  `json:"id"`
	FullName       string `json:"fullName"`
	DefaultBranch  string `json:"defaultBranch"`
	Private        bool   `json:"private"`
	InstallationID int64  `json:"-"`
}

const perPage = 100

// Repos lists what both the user and the GitHub App can reach.
func (s *Service) Repos(ctx context.Context, userID string) ([]Repo, error) {
	_, token, err := s.userToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	auth := "Bearer " + token
	out := []Repo{}
	var inst struct{ Installations []struct{ ID int64 } }
	if err := s.api(ctx, http.MethodGet, fmt.Sprintf("/user/installations?per_page=%d", perPage), auth, nil, &inst); err != nil {
		return nil, err
	}
	for _, i := range inst.Installations {
		for page := 1; page <= 20; page++ {
			var list struct {
				Repositories []struct {
					ID            int64
					FullName      string `json:"full_name"`
					DefaultBranch string `json:"default_branch"`
					Private       bool
				}
			}
			if err := s.api(ctx, http.MethodGet, fmt.Sprintf("/user/installations/%d/repositories?per_page=%d&page=%d", i.ID, perPage, page), auth, nil, &list); err != nil {
				return nil, err
			}
			for _, r := range list.Repositories {
				out = append(out, Repo{r.ID, r.FullName, r.DefaultBranch, r.Private, i.ID})
			}
			if len(list.Repositories) < perPage {
				break
			}
		}
	}
	return out, nil
}

// RepoAccess confirms a user can reach a repository. Never trust an ID from
// the browser: the App itself can see other people's repositories.
func (s *Service) RepoAccess(ctx context.Context, userID string, repoID int64) (string, int64, error) {
	repos, err := s.Repos(ctx, userID)
	if err != nil {
		return "", 0, err
	}
	var connector string
	if err := s.Pool.QueryRow(ctx, `SELECT id FROM git_connectors WHERE user_id = $1 AND unlinked_at IS NULL`, userID).Scan(&connector); err != nil {
		return "", 0, err
	}
	for _, r := range repos {
		if r.ID == repoID {
			return connector, r.InstallationID, nil
		}
	}
	return "", 0, apperr.New(http.StatusForbidden, "your GitHub account cannot reach that repository")
}

// CloneSource returns the repository URL of an app and a token that can only
// read that repository, for an hour.
func (s *Service) CloneSource(ctx context.Context, appID string) (string, string, error) {
	app := s.Config()
	if app == nil {
		return "", "", errNotConfigured
	}
	var installation, repo int64
	err := s.Pool.QueryRow(ctx, `
		SELECT a.github_installation_id, a.github_repo_id FROM apps a JOIN git_connectors c ON c.id = a.git_connector_id
		WHERE a.id = $1 AND c.unlinked_at IS NULL`, appID).Scan(&installation, &repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", apperr.Conflict("the GitHub account behind this app is no longer linked")
	}
	if err != nil {
		return "", "", err
	}
	jwt, err := appJWT(app)
	if err != nil {
		return "", "", err
	}
	var out struct {
		Token        string
		Repositories []struct {
			ID       int64
			CloneURL string `json:"clone_url"`
		}
	}
	body := map[string]any{"repository_ids": []int64{repo}, "permissions": map[string]string{"contents": "read"}}
	if err := s.api(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", installation), "Bearer "+jwt, body, &out); err != nil {
		return "", "", err
	}
	if len(out.Repositories) == 1 && out.Repositories[0].CloneURL != "" {
		return out.Repositories[0].CloneURL, out.Token, nil
	}
	var r struct {
		CloneURL string `json:"clone_url"`
	}
	err = s.api(ctx, http.MethodGet, fmt.Sprintf("/repositories/%d", repo), "Bearer "+out.Token, nil, &r)
	return r.CloneURL, out.Token, err
}

func appJWT(app *config.GitHub) (string, error) {
	now := time.Now()
	enc := base64.RawURLEncoding
	claims, err := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": app.AppID})
	if err != nil {
		return "", err
	}
	unsigned := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, app.PrivateKey, crypto.SHA256, sum[:])
	return unsigned + "." + enc.EncodeToString(sig), err
}

func (s *Service) api(ctx context.Context, method, path, authorization string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.APIURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "harbour")
	res, err := client.Do(req)
	if err != nil {
		return apperr.New(http.StatusBadGateway, "GitHub is not responding")
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return apperr.New(http.StatusBadGateway, "GitHub answered %s", res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 20<<20)).Decode(out)
}

type Push struct {
	RepoID  int64
	Branch  string
	SHA     string
	Message string
}

// ParseWebhook verifies a delivery. It returns nil for events to ignore.
func (s *Service) ParseWebhook(event, signature string, body []byte) (*Push, error) {
	app := s.Config()
	if app == nil {
		return nil, errNotConfigured
	}
	mac := hmac.New(sha256.New, []byte(app.WebhookSecret))
	mac.Write(body)
	got, err := hex.DecodeString(strings.TrimPrefix(signature, "sha256="))
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return nil, apperr.New(http.StatusUnauthorized, "invalid signature")
	}
	if event != "push" {
		return nil, nil
	}
	var p struct {
		Ref        string
		After      string
		Deleted    bool
		Repository struct{ ID int64 }
		HeadCommit *struct{ Message string } `json:"head_commit"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, apperr.Invalid("invalid payload")
	}
	branch, ok := strings.CutPrefix(p.Ref, "refs/heads/")
	if !ok || p.Deleted {
		return nil, nil
	}
	push := &Push{RepoID: p.Repository.ID, Branch: branch, SHA: p.After}
	if p.HeadCommit != nil {
		push.Message, _, _ = strings.Cut(p.HeadCommit.Message, "\n")
	}
	return push, nil
}
