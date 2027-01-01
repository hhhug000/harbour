// Package apps manages applications, who may use which name, and servers.
package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/hhhug000/harbour/internal/settings"
	"github.com/hhhug000/harbour/internal/source"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	Pool   *pgxpool.Pool
	Sealer *crypto.Sealer
	Config *settings.Store
	// RepoAccess confirms that a user can reach a GitHub repository.
	RepoAccess func(ctx context.Context, userID string, repoID int64) (connectorID string, installationID int64, err error)
}

func (s *Service) zone() string { return s.Config.Get().General.AppsDomain }

// Settings are the fields a user may set. Harbour works out the Dockerfile,
// folder, start command, port and health check that are left empty.
type Settings struct {
	Name           string  `json:"name"`
	Subdomain      string  `json:"subdomain"`
	GitURL         *string `json:"gitUrl"`
	GitBranch      *string `json:"gitBranch"`
	GitHubRepoID   *int64  `json:"githubRepoId"`
	AutoDeploy     bool    `json:"autoDeploy"`
	DockerfilePath string  `json:"dockerfilePath"`
	Folder         string  `json:"folder"`
	StartCommand   string  `json:"startCommand"`
	ContainerPort  int     `json:"containerPort"`
	HealthPath     string  `json:"healthPath"`
	MultiServer    bool    `json:"multiServer"`
}

// Overrides are an administrator's exceptions for one app. Nil values follow
// the settings; without servers, Harbour chooses them.
type Overrides struct {
	MemoryMB      *int     `json:"memoryMb"`
	CPUMillis     *int     `json:"cpuMillis"`
	HealthTimeout *int     `json:"healthTimeout"`
	Strategy      *string  `json:"strategy"`
	SoakSeconds   *int     `json:"soakSeconds"`
	FailurePolicy *string  `json:"failurePolicy"`
	MinCopies     *int     `json:"minCopies"`
	MaxCopies     *int     `json:"maxCopies"`
	NodeIDs       []string `json:"nodeIds"` // in rollout order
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
	Owner       string     `json:"owner"`
	Last        *Latest    `json:"last"`                // newest deployment
	Screenshot  *int64     `json:"screenshot"`          // when it was taken; nil if there is none
	Overrides   *Overrides `json:"overrides,omitempty"` // for administrators
}

type Latest struct {
	ID        string    `json:"id"`
	Number    int       `json:"number"`
	Status    string    `json:"status"`
	Trigger   string    `json:"trigger"`
	CommitSHA *string   `json:"commitSha"`
	Message   *string   `json:"commitMessage"`
	Framework *string   `json:"framework"`
	CreatedAt time.Time `json:"createdAt"`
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
	       a.github_repo_id, a.git_token_enc IS NOT NULL, a.auto_deploy, a.dockerfile_path, a.folder, a.start_command, a.container_port, a.memory_mb,
	       a.cpu_millis, a.strategy, a.canary_soak_seconds, a.failure_policy, a.healthcheck_path, a.healthcheck_timeout_s, a.multi_server, a.min_copies, a.max_copies,
	       a.deleting_at IS NOT NULL, a.created_at,
	       ARRAY(SELECT node_id::text FROM app_nodes WHERE app_id = a.id ORDER BY position),
	       coalesce((SELECT display_name FROM users WHERE id = a.owner_user_id), (SELECT name FROM orgs WHERE id = a.owner_org_id)),
	       (SELECT json_build_object('id', id, 'number', number, 'status', status, 'trigger', trigger, 'commitSha', commit_sha,
	          'commitMessage', commit_message, 'framework', framework, 'createdAt', created_at) FROM deployments WHERE app_id = a.id AND kind <> 'scale' ORDER BY number DESC LIMIT 1),
	       (SELECT coalesce(json_agg(json_build_object('nodeId', n.id, 'nodeName', n.name, 'deploymentId', d.id, 'number', d.number) ORDER BY n.name, i.slot), '[]')
	        FROM app_instances i JOIN nodes n ON n.id = i.node_id JOIN deployments d ON d.id = i.deployment_id
	        WHERE i.app_id = a.id AND i.state = 'live'),
	       (SELECT extract(epoch FROM taken_at)::bigint FROM app_screenshots WHERE app_id = a.id AND image IS NOT NULL)
	FROM apps a`

func (s *Service) scan(row pgx.CollectableRow, admin bool) (App, error) {
	var a App
	var o Overrides
	var live, last []byte
	err := row.Scan(&a.ID, &a.OwnerUserID, &a.OwnerOrgID, &a.Name, &a.Subdomain, &a.Hostname, &a.SourceType, &a.GitURL, &a.GitBranch,
		&a.GitHubRepoID, &a.HasGitToken, &a.AutoDeploy, &a.DockerfilePath, &a.Folder, &a.StartCommand, &a.ContainerPort, &o.MemoryMB,
		&o.CPUMillis, &o.Strategy, &o.SoakSeconds, &o.FailurePolicy, &a.HealthPath, &o.HealthTimeout, &a.MultiServer, &o.MinCopies, &o.MaxCopies,
		&a.Deleting, &a.CreatedAt, &o.NodeIDs, &a.Owner, &last, &live, &a.Screenshot)
	if err != nil {
		return a, err
	}
	if admin {
		a.Overrides = &o
	}
	if last != nil {
		if err := json.Unmarshal(last, &a.Last); err != nil {
			return a, err
		}
	}
	a.URL = s.Address(a.Hostname)
	return a, json.Unmarshal(live, &a.Live)
}

// Address returns where visitors find an app.
func (s *Service) Address(hostname string) string {
	public := s.Config.Get().PublicURL
	u := *public
	u.Host = hostname
	if p := public.Port(); p != "" {
		u.Host += ":" + p
	}
	return u.String()
}

// visible limits rows to apps the user owns, directly or through an org.
const visible = ` ($1 OR a.owner_user_id = $2 OR a.owner_org_id IN (SELECT org_id FROM org_members WHERE user_id = $2))`

func (s *Service) List(ctx context.Context, u auth.User) ([]App, error) {
	rows, err := s.Pool.Query(ctx, selectApp+` WHERE`+visible+` ORDER BY a.name`, u.IsAdmin, u.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (App, error) { return s.scan(r, u.IsAdmin) })
}

func (s *Service) Get(ctx context.Context, u auth.User, id string) (App, error) {
	rows, err := s.Pool.Query(ctx, selectApp+` WHERE`+visible+` AND a.id::text = $3`, u.IsAdmin, u.ID, id)
	if err != nil {
		return App{}, err
	}
	a, err := pgx.CollectExactlyOneRow(rows, func(r pgx.CollectableRow) (App, error) { return s.scan(r, u.IsAdmin) })
	return a, apperr.FromDB(err)
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var errSubdomain = apperr.Invalid("the subdomain may use a-z, 0-9 and hyphens, up to 63 characters")

func (st *Settings) normalize(sourceType string) error {
	st.Name, st.Subdomain = strings.TrimSpace(st.Name), strings.ToLower(strings.TrimSpace(st.Subdomain))
	if st.Name == "" || len(st.Name) > 100 {
		return apperr.Invalid("enter a name of up to 100 characters")
	}
	if !label.MatchString(st.Subdomain) {
		return errSubdomain
	}
	var err error
	if st.DockerfilePath, err = source.CleanPath(st.DockerfilePath); err != nil {
		return apperr.Invalid("the Dockerfile path %v", err)
	}
	if st.DockerfilePath == "Dockerfile" { // used anyway if there is one
		st.DockerfilePath = ""
	}
	if st.Folder, err = source.CleanPath(st.Folder); err != nil {
		return apperr.Invalid("the folder %v", err)
	}
	st.StartCommand = strings.TrimSpace(st.StartCommand)
	if len(st.StartCommand) > 1000 || strings.ContainsAny(st.StartCommand, "\r\n\x00") {
		return apperr.Invalid("the start command must be one line of up to 1000 characters")
	}
	if st.HealthPath != "" && (!strings.HasPrefix(st.HealthPath, "/") || strings.ContainsAny(st.HealthPath, " \r\n#")) {
		return apperr.Invalid("the health check path must start with /")
	}
	if st.ContainerPort < 0 || st.ContainerPort > 65535 {
		return apperr.Invalid("the port must be between 1 and 65535")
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
		if err := checkMember(ctx, tx, u, req.OrgID); err != nil {
			return err
		}
		if err := s.CheckName(ctx, tx, userID, req.OrgID, req.Subdomain, ""); err != nil {
			return err
		}
		st := req.Settings
		if err := tx.QueryRow(ctx, `
			INSERT INTO apps (owner_user_id, owner_org_id, name, subdomain, zone, source_type, git_url, git_branch,
			  git_connector_id, github_installation_id, github_repo_id, auto_deploy, dockerfile_path, container_port,
			  healthcheck_path, multi_server, folder, start_command)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING id`,
			userID, req.OrgID, st.Name, st.Subdomain, s.zone(), req.SourceType, st.GitURL, st.GitBranch,
			connector, installation, st.GitHubRepoID, st.AutoDeploy, st.DockerfilePath, st.ContainerPort,
			st.HealthPath, st.MultiServer, st.Folder, st.StartCommand).Scan(&id); err != nil {
			return err
		}
		if req.GitToken != "" && req.SourceType == "git" {
			if err := s.setGitToken(ctx, tx, id, req.GitToken); err != nil {
				return err
			}
		}
		return nil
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

// Override replaces an app's exceptions. They apply from its next deployment.
func (s *Service) Override(ctx context.Context, id string, o Overrides) error {
	out := func(v *int, low, high int) bool { return v != nil && (*v < low || *v > high) }
	if out(o.MemoryMB, 16, 1<<20) || out(o.CPUMillis, 10, 256_000) || out(o.HealthTimeout, 1, 1800) || out(o.SoakSeconds, 0, 86_400) {
		return apperr.Invalid("a limit or timeout is out of range")
	}
	if out(o.MinCopies, 1, 100) || out(o.MaxCopies, 1, 100) || (o.MinCopies != nil && o.MaxCopies != nil && *o.MinCopies > *o.MaxCopies) {
		return apperr.Invalid("the number of copies must be between 1 and 100, and the fewest cannot be more than the most")
	}
	return apperr.FromDB(pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE apps SET memory_mb=$2, cpu_millis=$3, healthcheck_timeout_s=$4, strategy=$5, canary_soak_seconds=$6, failure_policy=$7, min_copies=$8, max_copies=$9
			WHERE id::text = $1`, id, o.MemoryMB, o.CPUMillis, o.HealthTimeout, o.Strategy, o.SoakSeconds, o.FailurePolicy, o.MinCopies, o.MaxCopies)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM app_nodes WHERE app_id = $1`, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO app_nodes (app_id, node_id, position)
			SELECT $1, n, i - 1 FROM unnest($2::uuid[]) WITH ORDINALITY AS t(n, i)`, id, o.NodeIDs)
		return err
	}))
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
			  container_port=$9, healthcheck_path=$10, multi_server=$11,
			  git_connector_id=coalesce($12, git_connector_id), github_installation_id=coalesce($13, github_installation_id),
			  folder=$14, start_command=$15
			WHERE id=$1`,
			id, st.Name, st.Subdomain, st.GitURL, st.GitBranch, st.GitHubRepoID, st.AutoDeploy, st.DockerfilePath,
			st.ContainerPort, st.HealthPath, st.MultiServer, connector, installation, st.Folder, st.StartCommand); err != nil {
			return err
		}
		if req.GitToken != nil && app.SourceType == "git" {
			if err := s.setGitToken(ctx, tx, id, *req.GitToken); err != nil {
				return err
			}
		}
		return nil
	}))
}

func sameHost(a, b string) bool {
	x, err1 := url.Parse(a)
	y, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && x.Scheme == y.Scheme && x.Host == y.Host
}

func checkMember(ctx context.Context, tx pgx.Tx, u auth.User, orgID *string) error {
	if orgID == nil {
		return nil
	}
	var member bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM org_members WHERE org_id::text = $1 AND user_id = $2)`,
		*orgID, u.ID).Scan(&member); err != nil {
		return err
	}
	if !member {
		return apperr.New(http.StatusForbidden, "you are not a member of that organisation")
	}
	return nil
}

// NameCheck tells whether a new app may use a subdomain. If not, Suggestion
// is a similar one that it may use, or empty.
type NameCheck struct {
	Problem    string `json:"problem"`
	Suggestion string `json:"suggestion"`
}

func (s *Service) TryName(ctx context.Context, u auth.User, orgID *string, want string) (v NameCheck, err error) {
	if !label.MatchString(want) {
		return NameCheck{Problem: errSubdomain.Error()}, nil
	}
	userID := &u.ID
	if orgID != nil {
		userID = nil
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := checkMember(ctx, tx, u, orgID); err != nil {
			return err
		}
		// usable separates a refusal, which is an answer, from a failure.
		usable := func(name string) (problem string, err error) {
			err = s.CheckName(ctx, tx, userID, orgID, name, "")
			var refused *apperr.Error
			if errors.As(err, &refused) {
				return refused.Error(), nil
			}
			return "", err
		}
		if v.Problem, err = usable(want); err != nil || v.Problem == "" {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT label_pattern FROM domain_acls WHERE zone = $3
			  AND (user_id = $1 OR org_id = $2 OR org_id IN (SELECT org_id FROM org_members WHERE user_id = $1))
			ORDER BY label_pattern LIMIT 5`, userID, orgID, s.zone())
		if err != nil {
			return err
		}
		patterns, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, name := range alternatives(want, patterns) {
			if problem, err := usable(name); err != nil {
				return err
			} else if problem == "" {
				v.Suggestion = name
				return nil
			}
		}
		return nil
	})
	return v, err
}

// alternatives lists names like want, first those that fit the grants.
func alternatives(want string, patterns []string) (names []string) {
	bases := []string{want}
	var exact []string
	for _, p := range patterns {
		if prefix, open := strings.CutSuffix(p, "*"); !open {
			exact = append(exact, p)
		} else if !strings.HasPrefix(want, prefix) {
			bases = append(bases, prefix+want)
		}
	}
	for _, base := range bases {
		base = strings.TrimRight(base[:min(len(base), 61)], "-")
		names = append(names, base)
		for n := 2; n <= 9; n++ {
			names = append(names, fmt.Sprintf("%s-%d", base, n))
		}
	}
	return append(names, exact...)
}

// CheckName enforces grants, then reserved names, then uniqueness. An org's
// app needs a grant to the org; a user's app may also use their orgs' grants.
func (s *Service) CheckName(ctx context.Context, tx pgx.Tx, userID, orgID *string, subdomain, appID string) error {
	var allowed, reserved, taken bool
	zone := s.zone()
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND is_admin)
		    OR EXISTS (
		      SELECT 1 FROM domain_acls g
		      WHERE g.zone = $3
		        AND (g.user_id = $1 OR g.org_id = $2 OR g.org_id IN (SELECT org_id FROM org_members WHERE user_id = $1))
		        AND (g.label_pattern = $4 OR (right(g.label_pattern, 1) = '*' AND starts_with($4, left(g.label_pattern, -1))))),
		  EXISTS (SELECT 1 FROM reserved_names WHERE label = $4),
		  EXISTS (SELECT 1 FROM apps WHERE zone = $3 AND subdomain = $4 AND id::text <> $5)`,
		userID, orgID, zone, subdomain, appID).Scan(&allowed, &reserved, &taken)
	c := s.Config.Get()
	host := subdomain + "." + zone
	reserved = reserved || host == c.PublicURL.Hostname() ||
		slices.ContainsFunc(c.General.Routes, func(r settings.Route) bool { return r.Host == host })
	switch {
	case err != nil:
		return err
	case !allowed:
		return apperr.New(http.StatusForbidden, "no permission to use %s.%s; an administrator can grant it", subdomain, zone)
	case reserved:
		return apperr.Conflict("%s.%s is reserved", subdomain, zone)
	case taken:
		return apperr.Conflict("%s.%s is already in use", subdomain, zone)
	}
	return nil
}

// Env returns the decrypted environment of an app.
func (s *Service) Env(ctx context.Context, appID string) (map[string]string, error) {
	var sealed []byte
	if err := s.Pool.QueryRow(ctx, `SELECT env_enc FROM apps WHERE id = $1`, appID).Scan(&sealed); err != nil {
		return nil, apperr.FromDB(err)
	}
	return s.OpenEnv(sealed, appID)
}

// OpenEnv decrypts a copy of an app's variables.
func (s *Service) OpenEnv(sealed []byte, appID string) (map[string]string, error) {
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

// Variables returns what an app is built and run with: the variables in a
// sealed copy, and its own address unless they already set one.
func (s *Service) Variables(ctx context.Context, sealed []byte, appID string) (map[string]string, error) {
	env, err := s.OpenEnv(sealed, appID)
	if err != nil {
		return nil, err
	}
	if _, ok := env["HARBOUR_URL"]; !ok {
		var hostname string
		if err := s.Pool.QueryRow(ctx, `SELECT hostname FROM apps WHERE id = $1`, appID).Scan(&hostname); err != nil {
			return nil, err
		}
		env["HARBOUR_URL"] = s.Address(hostname)
	}
	return env, nil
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
		env, err := s.OpenEnv(sealed, id)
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
