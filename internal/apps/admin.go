package apps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/jackc/pgx/v5"
)

type Node struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	AdvertiseAddr *string    `json:"advertiseAddr"`
	IsBuilder     bool       `json:"isBuilder"`
	LastSeenAt    *time.Time `json:"lastSeenAt"`
	Online        bool       `json:"online"`
	AcceptsApps   bool       `json:"acceptsApps"`
	Apps          int        `json:"apps"` // running here
}

func (s *Service) Nodes(ctx context.Context) ([]Node, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, name, host(advertise_addr), is_builder, last_seen_at, coalesce(last_seen_at > now() - interval '45 seconds', false),
		       accepts_apps, (SELECT count(DISTINCT app_id) FROM app_instances WHERE node_id = nodes.id AND state = 'live')
		FROM nodes ORDER BY position, name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Node])
}

var nodeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)

func hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// CreateNode returns a token that is shown once; only its hash is kept.
func (s *Service) CreateNode(ctx context.Context, name string, builder bool) (string, error) {
	if !nodeName.MatchString(name) {
		return "", apperr.Invalid("a server name may use letters, digits, dots, hyphens and underscores")
	}
	token := newToken()
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO nodes (name, token_hash, is_builder, position) SELECT $1, $2, $3, coalesce(max(position), 0) + 1 FROM nodes`, name, hash(token), builder)
	return token, apperr.FromDB(err)
}

func (s *Service) RotateNodeToken(ctx context.Context, id string) (string, error) {
	token := newToken()
	tag, err := s.Pool.Exec(ctx, `UPDATE nodes SET token_hash = $2 WHERE id::text = $1`, id, hash(token))
	if err == nil && tag.RowsAffected() == 0 {
		err = apperr.NotFound
	}
	return token, err
}

func (s *Service) UpdateNode(ctx context.Context, id, name string, builder, acceptsApps bool) error {
	if !nodeName.MatchString(name) {
		return apperr.Invalid("a server name may use letters, digits, dots, hyphens and underscores")
	}
	return s.one(ctx, `UPDATE nodes SET name = $2, is_builder = $3, accepts_apps = $4 WHERE id::text = $1`, id, name, builder, acceptsApps)
}

// OrderNodes sets the order in which rollouts visit the servers.
func (s *Service) OrderNodes(ctx context.Context, ids []string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE nodes SET position = t.i FROM unnest($1::text[]) WITH ORDINALITY AS t(id, i) WHERE nodes.id::text = t.id`, ids)
	return err
}

func (s *Service) DeleteNode(ctx context.Context, id string) error {
	// Old steps and instances are history; a server that apps use stays. Apps
	// being deleted do not count, or a dead server would keep them forever.
	return apperr.FromDB(pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var busy bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM app_nodes JOIN apps a ON a.id = app_id WHERE node_id::text = $1 AND a.deleting_at IS NULL)
			    OR EXISTS (SELECT 1 FROM app_instances JOIN apps a ON a.id = app_id WHERE node_id::text = $1 AND state IN ('live','retired') AND a.deleting_at IS NULL)`, id).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return apperr.Conflict("projects still run on this server or are pinned to it: stop placing projects here, then redeploy them")
		}
		for _, q := range []string{
			`DELETE FROM app_instances WHERE node_id::text = $1`,
			`DELETE FROM app_nodes WHERE node_id::text = $1`,
			`UPDATE deployment_steps SET node_id = NULL WHERE node_id::text = $1 AND state NOT IN ('pending','ready','running')`,
		} {
			if _, err := tx.Exec(ctx, q, id); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `DELETE FROM nodes WHERE id::text = $1`, id)
		if err == nil && tag.RowsAffected() == 0 {
			err = apperr.NotFound
		}
		return err
	}))
}

// EnsureNodes creates servers named in the configuration, as builders.
func (s *Service) EnsureNodes(ctx context.Context, tokens map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(tokens)) {
		if _, err := s.Pool.Exec(ctx, `
			INSERT INTO nodes (name, token_hash, is_builder, position) SELECT $1, $2, true, coalesce(max(position), 0) + 1 FROM nodes
			ON CONFLICT (name) DO UPDATE SET token_hash = excluded.token_hash`, name, hash(tokens[name])); err != nil {
			return err
		}
	}
	return nil
}

var ErrBadToken = errors.New("unknown agent token")

// AuthenticateNode identifies an agent and records that it is alive.
func (s *Service) AuthenticateNode(ctx context.Context, token string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `UPDATE nodes SET last_seen_at = now() WHERE token_hash = $1 AND disabled_at IS NULL RETURNING id`, hash(token)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrBadToken
	}
	return id, err
}

func (s *Service) SetNodeAddr(ctx context.Context, id string, addr netip.Addr) error {
	_, err := s.Pool.Exec(ctx, `UPDATE nodes SET advertise_addr = $2 WHERE id = $1 AND advertise_addr IS DISTINCT FROM $2`, id, addr)
	return err
}

func (s *Service) one(ctx context.Context, sql string, args ...any) error {
	tag, err := s.Pool.Exec(ctx, sql, args...)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.NotFound
	}
	return apperr.FromDB(err)
}

type Grant struct {
	ID      string  `json:"id"`
	Pattern string  `json:"pattern"`
	UserID  *string `json:"userId"`
	OrgID   *string `json:"orgId"`
	Holder  string  `json:"holder"`
}

func (s *Service) Grants(ctx context.Context) ([]Grant, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT g.id, g.label_pattern, g.user_id, g.org_id, coalesce(u.display_name, o.name)
		FROM domain_acls g LEFT JOIN users u ON u.id = g.user_id LEFT JOIN orgs o ON o.id = g.org_id
		WHERE g.zone = $1 ORDER BY 5, 2`, s.zone())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Grant])
}

func (s *Service) CreateGrant(ctx context.Context, by auth.User, g Grant) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO domain_acls (zone, label_pattern, user_id, org_id, created_by) VALUES ($1, $2, $3, $4, $5)`,
		s.zone(), strings.ToLower(strings.TrimSpace(g.Pattern)), g.UserID, g.OrgID, by.ID)
	return apperr.FromDB(err)
}

func (s *Service) DeleteGrant(ctx context.Context, id string) error {
	return s.one(ctx, `DELETE FROM domain_acls WHERE id::text = $1`, id)
}

type Reserved struct {
	Label  string  `json:"label"`
	Reason *string `json:"reason"`
}

func (s *Service) Reserved(ctx context.Context) ([]Reserved, error) {
	rows, err := s.Pool.Query(ctx, `SELECT label, reason FROM reserved_names ORDER BY label`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Reserved])
}

func (s *Service) Reserve(ctx context.Context, name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if !label.MatchString(name) {
		return apperr.Invalid("a name may use a-z, 0-9 and hyphens")
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO reserved_names (label, reason) VALUES ($1, 'administrator')`, name)
	return apperr.FromDB(err)
}

func (s *Service) Unreserve(ctx context.Context, name string) error {
	if host := s.Config.Get().PublicURL.Hostname(); name+"."+s.zone() == host {
		return apperr.Conflict("the dashboard uses this name")
	}
	return s.one(ctx, `DELETE FROM reserved_names WHERE label = $1`, name)
}

type Account struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Email     *string    `json:"email"`
	IsAdmin   bool       `json:"isAdmin"`
	Disabled  bool       `json:"disabled"`
	LastLogin *time.Time `json:"lastLogin"`
}

func (s *Service) Users(ctx context.Context) ([]Account, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id, display_name, email, is_admin, disabled_at IS NOT NULL,
		       (SELECT max(last_login_at) FROM oauth_identities WHERE user_id = u.id)
		FROM users u ORDER BY display_name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Account])
}

func (s *Service) UpdateUser(ctx context.Context, by auth.User, id string, admin, disabled bool) error {
	if id == by.ID {
		return apperr.Conflict("you cannot change your own access")
	}
	return s.one(ctx, `
		UPDATE users SET is_admin = $2, disabled_at = CASE WHEN $3 THEN coalesce(disabled_at, now()) END WHERE id::text = $1`, id, admin, disabled)
}

type Org struct {
	ID      string   `json:"id"`
	Slug    string   `json:"slug"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
}

type Member struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
	Role   string `json:"role"`
}

// Orgs lists every org for an administrator, otherwise the user's own.
func (s *Service) Orgs(ctx context.Context, u auth.User) ([]Org, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT o.id, o.slug, o.name,
		       (SELECT coalesce(json_agg(json_build_object('userId', u.id, 'name', u.display_name, 'role', m.role) ORDER BY u.display_name), '[]')
		        FROM org_members m JOIN users u ON u.id = m.user_id WHERE m.org_id = o.id)
		FROM orgs o
		WHERE $1 OR EXISTS (SELECT 1 FROM org_members WHERE org_id = o.id AND user_id = $2)
		ORDER BY o.name`, u.IsAdmin, u.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Org, error) {
		var o Org
		var members []byte
		if err := row.Scan(&o.ID, &o.Slug, &o.Name, &members); err != nil {
			return o, err
		}
		return o, json.Unmarshal(members, &o.Members)
	})
}

func (s *Service) CreateOrg(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
	if slug == "" {
		return apperr.Invalid("enter a name")
	}
	_, err := s.Pool.Exec(ctx, `INSERT INTO orgs (slug, name) VALUES ($1, $2)`, slug, name)
	return apperr.FromDB(err)
}

func (s *Service) DeleteOrg(ctx context.Context, id string) error {
	return s.one(ctx, `DELETE FROM orgs WHERE id::text = $1`, id)
}

func (s *Service) SetMember(ctx context.Context, orgID, userID, role string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO org_members (org_id, user_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (org_id, user_id) DO UPDATE SET role = excluded.role`, orgID, userID, role)
	return apperr.FromDB(err)
}

func (s *Service) RemoveMember(ctx context.Context, orgID, userID string) error {
	return s.one(ctx, `DELETE FROM org_members WHERE org_id::text = $1 AND user_id::text = $2`, orgID, userID)
}
