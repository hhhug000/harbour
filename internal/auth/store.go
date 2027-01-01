package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type User struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Email     *string `json:"email"`
	IsAdmin   bool    `json:"isAdmin"`
	SessionID string  `json:"-"`
	CLI       bool    `json:"-"` // signed in with the harbour command
}

type LinkedIdentity struct {
	ID          string     `json:"id"`
	Provider    string     `json:"provider"`
	Email       *string    `json:"email"`
	LastLoginAt *time.Time `json:"lastLoginAt"`
}

type Session struct {
	ID         string    `json:"id"`
	UserAgent  *string   `json:"userAgent"`
	IP         *string   `json:"ip"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	Current    bool      `json:"current"`
	CLI        bool      `json:"cli"` // the harbour command; userAgent is its computer's name
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// resolve finds the account for an identity, creating it if that is allowed.
func (s *Service) resolve(ctx context.Context, id Identity) (userID string, err error) {
	admin := s.isBootstrapAdmin(id)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var disabled bool
		err := tx.QueryRow(ctx, `
			UPDATE oauth_identities i
			SET email = $3, email_verified = $4, last_login_at = now()
			FROM users u
			WHERE i.provider = $1 AND i.subject = $2 AND u.id = i.user_id
			RETURNING u.id, u.disabled_at IS NOT NULL`,
			id.Provider, id.Subject, nullable(id.Email), id.EmailVerified).Scan(&userID, &disabled)
		switch {
		case err == nil && disabled:
			return ErrDisabled
		case err == nil:
			if admin {
				_, err = tx.Exec(ctx, `UPDATE users SET is_admin = true WHERE id = $1`, userID)
			}
			return err
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if s.firstIsAdmin {
			if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM users)`).Scan(&admin); err != nil {
				return err
			}
		}
		if !s.settings.Get().Login.OpenSignup && !admin {
			return ErrSignupClosed
		}
		// Never match an existing account by email: providers differ in how
		// they check addresses, and a match would hand the account over.
		if err := tx.QueryRow(ctx, `INSERT INTO users (display_name, email, is_admin) VALUES ($1, $2, $3) RETURNING id`,
			id.Name, nullable(id.Email), admin).Scan(&userID); err != nil {
			return err
		}
		return insertIdentity(ctx, tx, userID, id)
	})
	return userID, err
}

func insertIdentity(ctx context.Context, tx pgx.Tx, userID string, id Identity) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO oauth_identities (user_id, provider, subject, email, email_verified, last_login_at)
		VALUES ($1, $2, $3, $4, $5, now())`,
		userID, id.Provider, id.Subject, nullable(id.Email), id.EmailVerified)
	return err
}

func (s *Service) link(ctx context.Context, userID string, id Identity) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return insertIdentity(ctx, tx, userID, id) })
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}
	var owner string
	if err := s.pool.QueryRow(ctx, `SELECT user_id FROM oauth_identities WHERE provider = $1 AND subject = $2`,
		id.Provider, id.Subject).Scan(&owner); err != nil {
		return err
	}
	if owner != userID {
		return ErrIdentityInUse
	}
	return nil // already linked here
}

func (s *Service) Identities(ctx context.Context, userID string) ([]LinkedIdentity, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, provider, email, last_login_at FROM oauth_identities WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[LinkedIdentity])
}

func (s *Service) Unlink(ctx context.Context, userID, identityID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Lock the user so two requests cannot each remove one of the last two.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, userID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM oauth_identities WHERE id::text = $1 AND user_id = $2`, identityID, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		var left int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM oauth_identities WHERE user_id = $1`, userID).Scan(&left); err != nil {
			return err
		}
		if left == 0 {
			return ErrLastIdentity // rolls back
		}
		return nil
	})
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// StartSession returns the token for the cookie; only its hash is stored.
func (s *Service) StartSession(ctx context.Context, userID, userAgent, ip string) (string, error) {
	return s.startSession(ctx, userID, userAgent, ip, false)
}

func (s *Service) startSession(ctx context.Context, userID, userAgent, ip string, cli bool) (string, error) {
	var addr *netip.Addr
	if a, err := netip.ParseAddr(ip); err == nil {
		addr = &a
	}
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	token, lifetime := randomToken(), s.settings.Get().SessionLifetime()
	if cli {
		lifetime = s.settings.Get().CLIIdle()
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (user_id, token_hash, user_agent, ip, expires_at, cli) VALUES ($1, $2, $3, $4, $5, $6)`,
		userID, hashToken(token), nullable(userAgent), addr, time.Now().Add(lifetime), cli)
	return token, err
}

// Authenticate returns the user a browser's token belongs to, or ErrNoSession.
func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	return s.authenticate(ctx, token, false)
}

// AuthenticateCLI does the same for a token of the harbour command.
func (s *Service) AuthenticateCLI(ctx context.Context, token string) (User, error) {
	return s.authenticate(ctx, token, true)
}

func (s *Service) authenticate(ctx context.Context, token string, cli bool) (User, error) {
	if token == "" {
		return User{}, ErrNoSession
	}
	u := User{CLI: cli}
	idle := s.settings.Get().SessionIdle()
	if cli {
		idle = s.settings.Get().CLIIdle()
	}
	var stale bool
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.display_name, u.email, u.is_admin, s.id, s.last_seen_at < now() - interval '5 minutes'
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()
		  AND s.last_seen_at > $2 AND u.disabled_at IS NULL AND s.cli = $3`,
		hashToken(token), time.Now().Add(-idle), cli).
		Scan(&u.ID, &u.Name, &u.Email, &u.IsAdmin, &u.SessionID, &stale)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoSession
	}
	if err == nil && stale {
		_, err = s.pool.Exec(ctx, `
			UPDATE sessions SET last_seen_at = now(), expires_at = CASE WHEN cli THEN $2 ELSE expires_at END WHERE id = $1`, u.SessionID, time.Now().Add(idle))
	}
	return u, err
}

func (s *Service) Sessions(ctx context.Context, u User) ([]Session, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_agent, host(ip), created_at, last_seen_at, id = $2, cli
		FROM sessions
		WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now() AND (cli OR last_seen_at > $3)
		ORDER BY last_seen_at DESC`, u.ID, u.SessionID, time.Now().Add(-s.settings.Get().SessionIdle()))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Session])
}

func (s *Service) RevokeSession(ctx context.Context, userID, sessionID string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE sessions SET revoked_at = now() WHERE id::text = $1 AND user_id = $2 AND revoked_at IS NULL`,
		sessionID, userID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
