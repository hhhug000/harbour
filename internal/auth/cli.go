package auth

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// cliLoginLifetime is how long the command has to collect an approved sign-in.
const cliLoginLifetime = 2 * time.Minute

// ApproveCLI lets whoever knows the secret behind challenge sign in as a user.
func (s *Service) ApproveCLI(ctx context.Context, userID, challenge, name string) error {
	sum, err := hex.DecodeString(challenge)
	if err != nil || len(sum) != 32 {
		return ErrBadFlow
	}
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, ""))
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM cli_logins WHERE expires_at < now()`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO cli_logins (challenge, user_id, name, expires_at) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
			sum, userID, name, time.Now().Add(cliLoginLifetime))
		if err == nil && tag.RowsAffected() == 0 {
			return ErrBadFlow
		}
		return err
	})
}

// CollectCLI exchanges the secret of an approved sign-in for a token, once.
func (s *Service) CollectCLI(ctx context.Context, secret, ip string) (token string, u User, err error) {
	var userID, name string
	err = s.pool.QueryRow(ctx, `DELETE FROM cli_logins WHERE challenge = $1 AND expires_at > now() RETURNING user_id, name`, hashToken(secret)).Scan(&userID, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", u, ErrNotFound
	}
	if err != nil {
		return "", u, err
	}
	if token, err = s.startSession(ctx, userID, name, ip, true); err != nil {
		return "", u, err
	}
	u, err = s.AuthenticateCLI(ctx, token)
	return token, u, err
}
