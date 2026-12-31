// Package apps manages applications, who may use which name, and servers.
package apps

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/source"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	Pool      *pgxpool.Pool
	Sealer    *crypto.Sealer
	Zone      string
	PublicURL *url.URL
	// RepoAccess confirms that a user can reach a GitHub repository.
	RepoAccess func(ctx context.Context, userID string, repoID int64) (connectorID string, installationID int64, err error)
}

// Settings are the fields a user may set.
type Settings struct {
	Name           string   `json:"name"`
	Subdomain      string   `json:"subdomain"`
	GitURL         *string  `json:"gitUrl"`
	GitBranch      *string  `json:"gitBranch"`
	GitHubRepoID   *int64   `json:"githubRepoId"`
	AutoDeploy     bool     `json:"autoDeploy"`
	DockerfilePath string   `json:"dockerfilePath"`
	ContainerPort  int      `json:"containerPort"`
	MemoryMB       int      `json:"memoryMb"`
	CPUMillis      int      `json:"cpuMillis"`
	Strategy       string   `json:"strategy"`
	SoakSeconds    int      `json:"soakSeconds"`
	FailurePolicy  string   `json:"failurePolicy"`
	HealthPath     string   `json:"healthPath"`
	HealthTimeout  int      `json:"healthTimeout"`
	NodeIDs        []string `json:"nodeIds"` // in rollout order
}

type App struct {
	Settings
	ID          string     `json:"id"`
	OwnerUserID *string    `json:"ownerUserId"`
	OwnerOrgID  *string    `json:"ownerOrgId"`
	Hostname    string     `json:"hostname"`
	URL         string     `json:"url"`
	SourceType  string     `json:"sourceType"`
	HasGitToken bool       `json:"hasGitToken"`
	Deleting    bool       `json:"deleting"`
	CreatedAt   time.Time  `json:"createdAt"`
	Live        []Instance `json:"live"`
	LastStatus  *string    `json:"lastStatus"`
}

type Instance struct {
	NodeID       string `json:"nodeId"`
	NodeName     string `json:"nodeName"`
	DeploymentID string `json:"deploymentId"`
	Number       int    `json:"number"`
}

type CreateRequest struct {
	Settings
	SourceType string  `json:"sourceType"`
	OrgID      *string `json:"orgId"`
	GitToken   string  `json:"gitToken"`
}

type UpdateRequest struct {
	Settings
	GitToken *string `json:"gitToken"` // nil keeps it, empty removes it
}

const selectApp = `
	SELECT a.id, a.owner_user_id, a.owner_org_id, a.name, a.subdomain, a.hostname, a.source_type, a.git_url, a.git_branch,
	       a.github_repo_id, a.git_token_enc IS NOT NULL, a.auto_deploy, a.dockerfile_path, a.container_port, a.memory_mb,
	       a.cpu_millis, a.strategy, a.canary_soak_seconds, a.failure_policy, a.healthcheck_path, a.healthcheck_timeout_s,
	       a.deleting_at IS NOT NULL, a.created_at,
	       ARRAY(SELECT node_id::text FROM app_nodes WHERE app_id = a.id ORDER BY position),
	       (SELECT status FROM deployments WHERE app_id = a.id ORDER BY number DESC LIMIT 1),
	       (SELECT coalesce(json_agg(json_build_object('nodeId', n.id, 'nodeName', n.name, 'deploymentId', d.id, 'number', d.number) ORDER BY n.name), '[]')
	        FROM app_instances i JOIN nodes n ON n.id = i.node_id JOIN deployments d ON d.id = i.deployment_id
	        WHERE i.app_id = a.id AND i.state = 'live')
	FROM apps a`

func (s *Service) scan(row pgx.CollectableRow) (App, error) {
	var a App
	var live []byte
	err := row.Scan(&a.ID, &a.OwnerUserID, &a.OwnerOrgID, &a.Name, &a.Subdomain, &a.Hostname, &a.SourceType, &a.GitURL, &a.GitBranch,
		&a.GitHubRepoID, &a.HasGitToken, &a.AutoDeploy, &a.DockerfilePath, &a.ContainerPort, &a.MemoryMB,
		&a.CPUMillis, &a.Strategy, &a.SoakSeconds, &a.FailurePolicy, &a.HealthPath, &a.HealthTimeout,
		&a.Deleting, &a.CreatedAt, &a.NodeIDs, &a.LastStatus, &live)
	if err != nil {
		return a, err
	}
	u := *s.PublicURL
	u.Host = a.Hostname
	if p := s.PublicURL.Port(); p != "" {
		u.Host += ":" + p
	}
	a.URL = u.String()
	return a, json.Unmarshal(live, &a.Live)
}

// visible limits rows to apps the user owns, directly or through an org.
const visible = ` ($1 OR a.owner_user_id = $2 OR a.owner_org_id IN (SELECT org_id FROM org_members WHERE user_id = $2))`

func (s *Service) List(ctx context.Context, u auth.User) ([]App, error) {
	rows, err := s.Pool.Query(ctx, selectApp+` WHERE`+visible+` ORDER BY a.name`, u.IsAdmin, u.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, s.scan)
}

func (s *Service) Get(ctx context.Context, u auth.User, id string) (App, error) {
	rows, err := s.Pool.Query(ctx, selectApp+` WHERE`+visible+` AND a.id::text = $3`, u.IsAdmin, u.ID, id)
	if err != nil {
		return App{}, err
	}
	a, err := pgx.CollectExactlyOneRow(rows, s.scan)
	return a, apperr.FromDB(err)
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (st *Settings) normalize(sourceType string) error {
	st.Name, st.Subdomain = strings.TrimSpace(st.Name), strings.ToLower(strings.TrimSpace(st.Subdomain))
	if st.Name == "" || len(st.Name) > 100 {
		return apperr.Invalid("enter a name of up to 100 characters")
	}
	if !label.MatchString(st.Subdomain) {
		return apperr.Invalid("the subdomain may use a-z, 0-9 and hyphens, up to 63 characters")
	}
	var err error
	if st.DockerfilePath, err = source.CleanDockerfile(st.DockerfilePath); err != nil {
		return apperr.Invalid("%v", err)
	}
	if !strings.HasPrefix(st.HealthPath, "/") || strings.ContainsAny(st.HealthPath, " \r\n#") {
		return apperr.Invalid("the health check path must start with /")
	}
	if len(st.NodeIDs) == 0 {
		return apperr.Invalid("choose at least one server")
	}
	if st.ContainerPort < 1 || st.ContainerPort > 65535 || st.MemoryMB < 16 || st.MemoryMB > 1<<20 || st.CPUMillis < 10 || st.CPUMillis > 256_000 ||
		st.HealthTimeout < 1 || st.HealthTimeout > 1800 || st.SoakSeconds < 0 || st.SoakSeconds > 86_400 {
		return apperr.Invalid("a port, limit or timeout is out of range")
	}
	if st.GitBranch != nil && (*st.GitBranch == "" || strings.HasPrefix(*st.GitBranch, "-")) {
		st.GitBranch = nil
	}
	switch sourceType {
	case "git":
		if st.GitURL == nil {
			return apperr.Invalid("enter a repository URL")
		}
		if err := source.CheckURL(*st.GitURL); err != nil {
			return apperr.Invalid("%v", err)
		}
		st.GitHubRepoID = nil
	case "github":
		if st.GitHubRepoID == nil {
			return apperr.Invalid("choose a repository")
		}
		if st.GitBranch == nil {
			return apperr.Invalid("choose a branch")
		}
		st.GitURL = nil
	case "zip":
		st.GitURL, st.GitHubRepoID, st.GitBranch = nil, nil, nil
	default:
		return apperr.Invalid("unknown source type")
	}
	return nil
}

func tokenContext(appID string) string { return "apps.git_token_enc:" + appID }
func envContext(appID string) string   { return "apps.env_enc:" + appID }

func (s *Service) Create(ctx context.Context, u auth.User, req CreateRequest) (string, error) {
	if err := req.normalize(req.SourceType); err != nil {
		return "", err
	}
	var userID *string
	if req.OrgID == nil {
		userID = &u.ID
	}
	var connector *string
	var installation *int64
	if req.SourceType == "github" {
		c, i, err := s.RepoAccess(ctx, u.ID, *req.GitHubRepoID)
		if err != nil {
			return "", err
		}
		connector, installation = &c, &i
	}
	var id string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if req.OrgID != nil {
			var member bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_members WHERE org_id::text = $1 AND user_id = $2)`,
				*req.OrgID, u.ID).Scan(&member); err != nil {
				return err
			}
			if !member {
				return apperr.New(http.StatusForbidden, "you are not a member of that organisation")
			}
		}
		if err := s.CheckName(ctx, tx, userID, req.OrgID, req.Subdomain, ""); err != nil {
			return err
		}
		st := req.Settings
		if err := tx.QueryRow(ctx, `
			INSERT INTO apps (owner_user_id, owner_org_id, name, subdomain, zone, source_type, git_url, git_branch,
			  git_connector_id, github_installation_id, github_repo_id, auto_deploy, dockerfile_path, container_port, memory_mb,
			  cpu_millis, strategy, canary_soak_seconds, failure_policy, healthcheck_path, healthcheck_timeout_s)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21) RETURNING id`,
			userID, req.OrgID, st.Name, st.Subdomain, s.Zone, req.SourceType, st.GitURL, st.GitBranch,
			connector, installation, st.GitHubRepoID, st.AutoDeploy, st.DockerfilePath, st.ContainerPort, st.MemoryMB,
			st.CPUMillis, st.Strategy, st.SoakSeconds, st.FailurePolicy, st.HealthPath, st.HealthTimeout).Scan(&id); err != nil {
			return err
		}
		if req.GitToken != "" && req.SourceType == "git" {
			if err := s.setGitToken(ctx, tx, id, req.GitToken); err != nil {
				return err
			}
		}
		return setNodes(ctx, tx, id, st.NodeIDs)
	})
	return id, apperr.FromDB(err)
}

func (s *Service) setGitToken(ctx context.Context, tx pgx.Tx, id, token string) error {
	var sealed []byte
	if token != "" {
		sealed = s.Sealer.Seal([]byte(token), tokenContext(id))
	}
	_, err := tx.Exec(ctx, `UPDATE apps SET git_token_enc = $2 WHERE id = $1`, id, sealed)
	return err
}

func setNodes(ctx context.Context, tx pgx.Tx, appID string, nodeIDs []string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM app_nodes WHERE app_id = $1`, appID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO app_nodes (app_id, node_id, position)
		SELECT $1, n, i - 1 FROM unnest($2::uuid[]) WITH ORDINALITY AS t(n, i)`, appID, nodeIDs)
	return err
}

func (s *Service) Update(ctx context.Context, u auth.User, id string, req UpdateRequest) error {
	app, err := s.Get(ctx, u, id)
	if err != nil {
		return err
	}
	if err := req.normalize(app.SourceType); err != nil {
		return err
	}
	var connector *string
	var installation *int64
	if app.SourceType == "github" && *req.GitHubRepoID != *app.GitHubRepoID {
		c, i, err := s.RepoAccess(ctx, u.ID, *req.GitHubRepoID)
		if err != nil {
			return err
		}
		connector, installation = &c, &i
	}
	if app.HasGitToken && req.GitToken == nil && req.GitURL != nil && !sameHost(*req.GitURL, *app.GitURL) {
		return apperr.Invalid("enter the access token again: the repository is on a different host")
	}
	st := req.Settings
	return apperr.FromDB(pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if st.Subdomain != app.Subdomain {
			if err := s.CheckName(ctx, tx, app.OwnerUserID, app.OwnerOrgID, st.Subdomain, app.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE apps SET name=$2, subdomain=$3, git_url=$4, git_branch=$5, github_repo_id=$6, auto_deploy=$7, dockerfile_path=$8,
			  container_port=$9, memory_mb=$10, cpu_millis=$11, strategy=$12, canary_soak_seconds=$13, failure_policy=$14,
			  healthcheck_path=$15, healthcheck_timeout_s=$16,
			  git_connector_id=coalesce($17, git_connector_id), github_installation_id=coalesce($18, github_installation_id)
			WHERE id=$1`,
			id, st.Name, st.Subdomain, st.GitURL, st.GitBranch, st.GitHubRepoID, st.AutoDeploy, st.DockerfilePath,
			st.ContainerPort, st.MemoryMB, st.CPUMillis, st.Strategy, st.SoakSeconds, st.FailurePolicy,
			st.HealthPath, st.HealthTimeout, connector, installation); err != nil {
			return err
		}
		if req.GitToken != nil && app.SourceType == "git" {
			if err := s.setGitToken(ctx, tx, id, *req.GitToken); err != nil {
				return err
			}
		}
		return setNodes(ctx, tx, id, st.NodeIDs)
	}))
}

func sameHost(a, b string) bool {
	x, err1 := url.Parse(a)
	y, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && x.Scheme == y.Scheme && x.Host == y.Host
}

// CheckName enforces grants, then reserved names, then uniqueness. An org's
// app needs a grant to the org; a user's app may also use their orgs' grants.
func (s *Service) CheckName(ctx context.Context, tx pgx.Tx, userID, orgID *string, subdomain, appID string) error {
	var allowed, reserved, taken bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND is_admin)
		    OR EXISTS (
		      SELECT 1 FROM domain_acls g
		      WHERE g.zone = $3
		        AND (g.user_id = $1 OR g.org_id = $2 OR g.org_id IN (SELECT org_id FROM org_members WHERE user_id = $1))
		        AND (g.label_pattern = $4 OR (right(g.label_pattern, 1) = '*' AND starts_with($4, left(g.label_pattern, -1))))),
		  EXISTS (SELECT 1 FROM reserved_names WHERE label = $4),
		  EXISTS (SELECT 1 FROM apps WHERE zone = $3 AND subdomain = $4 AND id::text <> $5)`,
		userID, orgID, s.Zone, subdomain, appID).Scan(&allowed, &reserved, &taken)
	switch {
	case err != nil:
		return err
	case !allowed:
		return apperr.New(http.StatusForbidden, "no permission to use %s.%s; an administrator can grant it", subdomain, s.Zone)
	case reserved:
		return apperr.Conflict("%s.%s is reserved", subdomain, s.Zone)
	case taken:
		return apperr.Conflict("%s.%s is already in use", subdomain, s.Zone)
	}
	return nil
}

// Env returns the decrypted environment of an app.
func (s *Service) Env(ctx context.Context, appID string) (map[string]string, error) {
	var sealed []byte
	if err := s.Pool.QueryRow(ctx, `SELECT env_enc FROM apps WHERE id = $1`, appID).Scan(&sealed); err != nil {
		return nil, apperr.FromDB(err)
	}
	return s.openEnv(sealed, appID)
}

func (s *Service) openEnv(sealed []byte, appID string) (map[string]string, error) {
	env := map[string]string{}
	if sealed == nil {
		return env, nil
	}
	plain, err := s.Sealer.Open(sealed, envContext(appID))
	if err != nil {
		return nil, err
	}
	return env, json.Unmarshal(plain, &env)
}

// EnvNames never returns values: they are write-only in the dashboard.
func (s *Service) EnvNames(ctx context.Context, u auth.User, id string) ([]string, error) {
	if _, err := s.Get(ctx, u, id); err != nil {
		return nil, err
	}
	env, err := s.Env(ctx, id)
	if err != nil {
		return nil, err
	}
	return append([]string{}, slices.Sorted(maps.Keys(env))...), nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (s *Service) ChangeEnv(ctx context.Context, u auth.User, id string, set map[string]string, remove []string) error {
	if _, err := s.Get(ctx, u, id); err != nil {
		return err
	}
	for k, v := range set {
		if !envName.MatchString(k) || strings.ContainsRune(v, 0) || len(v) > 64<<10 {
			return apperr.Invalid("%q is not a valid variable", k)
		}
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var sealed []byte
		if err := tx.QueryRow(ctx, `SELECT env_enc FROM apps WHERE id = $1 FOR UPDATE`, id).Scan(&sealed); err != nil {
			return err
		}
		env, err := s.openEnv(sealed, id)
		if err != nil {
			return err
		}
		for _, k := range remove {
			delete(env, k)
		}
		maps.Copy(env, set)
		plain, err := json.Marshal(env)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE apps SET env_enc = $2 WHERE id = $1`, id, s.Sealer.Seal(plain, envContext(id)))
		return err
	})
}

// GitToken returns an app's decrypted repository token, or "".
func (s *Service) GitToken(ctx context.Context, appID string) (string, error) {
	var sealed []byte
	if err := s.Pool.QueryRow(ctx, `SELECT git_token_enc FROM apps WHERE id = $1`, appID).Scan(&sealed); err != nil || sealed == nil {
		return "", err
	}
	plain, err := s.Sealer.Open(sealed, tokenContext(appID))
	return string(plain), err
}
