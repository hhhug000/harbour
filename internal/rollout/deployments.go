// Package rollout queues deployments and drives them across servers.
//
// The plan of a deployment is stored as deployment_steps. One worker at a time
// owns a deployment through its job's lease, so a restarted control plane
// carries on from the first unfinished step.
package rollout

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/settings"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Engine struct {
	Pool         *pgxpool.Pool
	Apps         *apps.Service
	DataDir      string
	usage        usage
	cleanProblem atomic.Pointer[string]
	// GitHubSource returns a clone URL and a short-lived token for an app.
	GitHubSource func(ctx context.Context, appID string) (cloneURL, token string, err error)
}

func (e *Engine) config() *settings.Current { return e.Apps.Config.Get() }

// frozen is the part of an app's configuration a deployment is pinned to.
type frozen struct {
	NodeIDs       []string `json:"nodeIds"`          // one per copy; chosen when the deployment begins
	Copies        int      `json:"copies,omitempty"` // wanted by scaling
	Strategy      string   `json:"strategy"`
	SoakSeconds   int      `json:"soakSeconds"`
	FailurePolicy string   `json:"failurePolicy"`
	HealthPath    string   `json:"healthPath"`
	HealthTimeout int      `json:"healthTimeout"`
	ContainerPort int      `json:"containerPort"`
	ExposedPort   int      `json:"exposedPort,omitempty"` // read from the source's Dockerfile
	MemoryMB      int64    `json:"memoryMb"`
	CPUMillis     int64    `json:"cpuMillis"`
	BaseMemoryMB  int64    `json:"baseMemoryMb"` // before scaling raised them
	BaseCPUMillis int64    `json:"baseCpuMillis"`
	PIDs          int64    `json:"pids"`
	LogMB         int      `json:"logMb"`
	Dockerfile    string   `json:"dockerfile"`
	Folder        string   `json:"folder,omitempty"`
	StartCommand  string   `json:"startCommand,omitempty"`
}

type Request struct {
	AppID     string
	Kind      string // deploy, redeploy or teardown
	Trigger   string // manual, webhook or upload
	UserID    *string
	CommitSHA string
	Message   string
	FromID    string // redeploy: the deployment whose image to run again
	Upload    bool   // the source is the ZIP stored for the returned ID
}

// Enqueue checks permission and adds a deployment to the queue.
func (e *Engine) Enqueue(ctx context.Context, tx pgx.Tx, r Request) (string, error) {
	var (
		s                     frozen
		ownerUser, ownerOrg   *string
		subdomain, sourceType string
		deleting              bool
		imageRef, digest, sha *string
		removed               bool
		message, framework    *string
	)
	c := e.config()
	s.PIDs, s.LogMB = int64(c.Limits.PIDs), c.Limits.LogMB
	err := tx.QueryRow(ctx, `
		SELECT owner_user_id, owner_org_id, subdomain, source_type, deleting_at IS NOT NULL,
		       coalesce(strategy, $2), coalesce(canary_soak_seconds, $3), coalesce(failure_policy, $4),
		       healthcheck_path, coalesce(healthcheck_timeout_s, $5), container_port, coalesce(memory_mb, $6), coalesce(cpu_millis, $7), dockerfile_path, folder, start_command
		FROM apps WHERE id = $1 FOR UPDATE`, r.AppID, c.Rollout.Strategy, c.Rollout.SoakSeconds, c.Rollout.FailurePolicy,
		c.Limits.HealthTimeout, c.Limits.MemoryMB, c.Limits.CPUMillis).
		Scan(&ownerUser, &ownerOrg, &subdomain, &sourceType, &deleting, &s.Strategy, &s.SoakSeconds, &s.FailurePolicy,
			&s.HealthPath, &s.HealthTimeout, &s.ContainerPort, &s.MemoryMB, &s.CPUMillis, &s.Dockerfile, &s.Folder, &s.StartCommand)
	if err != nil {
		return "", apperr.FromDB(err)
	}
	s.NodeIDs, s.BaseMemoryMB, s.BaseCPUMillis = []string{}, s.MemoryMB, s.CPUMillis
	available, err := candidates(ctx, tx, r.AppID)
	if err != nil {
		return "", err
	}
	if r.Kind != "teardown" {
		if deleting {
			return "", apperr.Conflict("this app is being deleted")
		}
		if len(available) == 0 {
			return "", apperr.Conflict("no server is available for this project; ask an administrator")
		}
		// Grants may have been withdrawn since the app was created.
		if err := e.Apps.CheckName(ctx, tx, ownerUser, ownerOrg, subdomain, r.AppID); err != nil {
			return "", err
		}
	}
	if r.CommitSHA != "" {
		sha, message = &r.CommitSHA, &r.Message
	}
	switch r.Kind {
	case "deploy":
		if c.Builds.Registry == "" {
			return "", apperr.Conflict("no image registry is set up; ask an administrator")
		}
		if sourceType == "zip" && !r.Upload {
			return "", apperr.Conflict("upload a ZIP file to deploy this app")
		}
	case "redeploy":
		err := tx.QueryRow(ctx, `SELECT image_ref, image_digest, commit_sha, commit_message, framework, image_removed_at IS NOT NULL FROM deployments WHERE id::text = $1 AND app_id = $2`,
			r.FromID, r.AppID).Scan(&imageRef, &digest, &sha, &message, &framework, &removed)
		if err != nil {
			return "", apperr.FromDB(err)
		}
		if digest == nil {
			return "", apperr.Conflict("that deployment did not produce an image")
		}
		if removed {
			return "", apperr.Conflict("that version is too old to run again: its image has been deleted")
		}
	}
	config, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO deployments (app_id, number, kind, trigger, triggered_by, commit_sha, commit_message, image_ref, image_digest, config, framework, env_enc)
		SELECT $1, coalesce(max(number), 0) + 1, $2, $3, $4, $5, $6, $7, $8, $9, $10, (SELECT env_enc FROM apps WHERE id = $1) FROM deployments WHERE app_id = $1
		RETURNING id`, r.AppID, r.Kind, r.Trigger, r.UserID, sha, message, imageRef, digest, config, framework).Scan(&id)
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `INSERT INTO jobs (app_id, deployment_id) VALUES ($1, $2)`, r.AppID, id)
	return id, err
}

// LogNodes lists the servers that have, or are about to have, containers of an app.
func (e *Engine) LogNodes(ctx context.Context, appID string) (map[string]string, error) {
	rows, err := e.Pool.Query(ctx, `
		SELECT id::text, name FROM nodes WHERE id IN (
		  SELECT node_id FROM app_instances WHERE app_id = $1
		  UNION SELECT s.node_id FROM deployment_steps s JOIN deployments d ON d.id = s.deployment_id
		  WHERE d.app_id = $1 AND d.finished_at IS NULL AND s.kind = 'start')`, appID)
	if err != nil {
		return nil, err
	}
	nodes := map[string]string{}
	var id, name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error { nodes[id] = name; return nil })
	return nodes, err
}

// Submit is Enqueue in its own transaction.
func (e *Engine) Submit(ctx context.Context, r Request) (id string, err error) {
	err = pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		id, err = e.Enqueue(ctx, tx, r)
		return err
	})
	return id, err
}

// Delete queues the removal of an app's containers, then of the app itself.
func (e *Engine) Delete(ctx context.Context, appID string, userID *string) (id string, err error) {
	err = pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		id, err = e.Enqueue(ctx, tx, Request{AppID: appID, Kind: "teardown", Trigger: "manual", UserID: userID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE apps SET deleting_at = coalesce(deleting_at, now()) WHERE id = $1`, appID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE deployments SET cancel_requested = true WHERE app_id = $1 AND id <> $2 AND finished_at IS NULL`, appID, id)
		return err
	})
	return id, err
}

const deleteRetry = 30 * time.Second

// resumeDeletes carries on with deletions that a server did not finish, once
// there is a server that can. Nobody has to watch or repeat them.
func (e *Engine) resumeDeletes(ctx context.Context) error {
	rows, err := e.Pool.Query(ctx, `
		SELECT id::text FROM apps a WHERE deleting_at IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM deployments WHERE app_id = a.id AND (finished_at IS NULL OR finished_at > now() - $1::interval))
		  AND (NOT EXISTS (SELECT 1 FROM app_instances WHERE app_id = a.id)
		    OR EXISTS (SELECT 1 FROM app_instances i JOIN nodes n ON n.id = i.node_id WHERE i.app_id = a.id AND n.last_seen_at > now() - interval '45 seconds'))`,
		deleteRetry)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range ids {
		_, submitErr := e.Submit(ctx, Request{AppID: id, Kind: "teardown", Trigger: "auto"})
		err = errors.Join(err, submitErr)
	}
	return err
}

func (e *Engine) Cancel(ctx context.Context, id string) error {
	tag, err := e.Pool.Exec(ctx, `
		UPDATE deployments SET cancel_requested = true WHERE id = $1 AND finished_at IS NULL AND kind <> 'teardown'`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return apperr.Conflict("this deployment can no longer be cancelled")
	}
	return err
}

type Deployment struct {
	ID          string     `json:"id"`
	AppID       string     `json:"appId"`
	Number      int        `json:"number"`
	Kind        string     `json:"kind"`
	Trigger     string     `json:"trigger"`
	TriggeredBy *string    `json:"triggeredBy"`
	CommitSHA   *string    `json:"commitSha"`
	Message     *string    `json:"commitMessage"`
	Digest      *string    `json:"imageDigest"` // nil once the image is deleted
	Framework   *string    `json:"framework"`   // what the source was detected as
	Status      string     `json:"status"`
	Error       *string    `json:"error"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedAt   *time.Time `json:"startedAt"`
	FinishedAt  *time.Time `json:"finishedAt"`
}

type Step struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Node       *string    `json:"node"`
	State      string     `json:"state"`
	Error      *string    `json:"error"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
}

const selectDeployment = `
	SELECT d.id, d.app_id, coalesce(d.number, 0), d.kind, d.trigger, u.display_name, d.commit_sha, d.commit_message,
	       CASE WHEN d.image_removed_at IS NULL THEN d.image_digest END, d.framework,
	       d.status, d.error, d.created_at, d.started_at, d.finished_at
	FROM deployments d LEFT JOIN users u ON u.id = d.triggered_by `

func (e *Engine) List(ctx context.Context, appID string) ([]Deployment, error) {
	rows, err := e.Pool.Query(ctx, selectDeployment+`WHERE d.app_id = $1 AND d.kind <> 'scale' ORDER BY d.number DESC LIMIT 50`, appID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Deployment])
}

func (e *Engine) Get(ctx context.Context, id string) (Deployment, error) {
	rows, err := e.Pool.Query(ctx, selectDeployment+`WHERE d.id::text = $1`, id)
	if err != nil {
		return Deployment{}, err
	}
	d, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Deployment])
	return d, apperr.FromDB(err)
}

func (e *Engine) Steps(ctx context.Context, id string) ([]Step, error) {
	rows, err := e.Pool.Query(ctx, `
		SELECT s.id, s.kind, n.name, s.state, s.error, s.started_at, s.finished_at
		FROM deployment_steps s LEFT JOIN nodes n ON n.id = s.node_id WHERE s.deployment_id = $1 ORDER BY s.position`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Step])
}

type LogLine struct {
	ID     int64     `json:"id"`
	Stream string    `json:"stream"`
	Line   string    `json:"line"`
	At     time.Time `json:"at"`
}

func (e *Engine) Logs(ctx context.Context, id string, after int64) ([]LogLine, error) {
	rows, err := e.Pool.Query(ctx, `
		SELECT id, stream, line, created_at FROM deployment_logs WHERE deployment_id = $1 AND id > $2 ORDER BY id LIMIT 1000`, id, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[LogLine])
}

func (e *Engine) log(ctx context.Context, deploymentID, stepID, stream, line string) error {
	_, err := e.Pool.Exec(ctx, `INSERT INTO deployment_logs (deployment_id, step_id, stream, line) VALUES ($1, nullif($2, '')::uuid, $3, $4)`,
		deploymentID, stepID, stream, line)
	return err
}

// UploadPath is where the ZIP of a deployment is kept until it is built.
func (e *Engine) UploadPath(id string) string { return filepath.Join(e.DataDir, "sources", id+".zip") }
func (e *Engine) contextPath(id string) string {
	return filepath.Join(e.DataDir, "sources", id+".tar.gz")
}

// ErrGone tells an agent to drop what it is doing.
var ErrGone = apperr.New(http.StatusGone, "this step is no longer wanted")
