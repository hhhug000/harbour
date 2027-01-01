package rollout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hhhug000/harbour/internal/source"
	"github.com/jackc/pgx/v5"
)

const (
	jobLease     = 60 * time.Second
	pollInterval = 300 * time.Millisecond
)

type jobRow struct {
	ID           int64
	AppID        string
	DeploymentID string
	Attempt      int
}

// claimJob takes the oldest runnable job. The partial unique index
// one_running_job_per_app settles races between workers.
func (e *Engine) claimJob(ctx context.Context) (jobRow, error) {
	// A lease that ran out belongs to a control plane that died.
	if _, err := e.Pool.Exec(ctx, `
		UPDATE jobs SET state = 'queued', lease_until = NULL, last_error = 'worker disappeared'
		WHERE state = 'running' AND lease_until < now()`); err != nil {
		return jobRow{}, err
	}
	rows, err := e.Pool.Query(ctx, `
		WITH next AS (
		  SELECT j.id FROM jobs j
		  WHERE j.state = 'queued' AND j.run_at <= now()
		    AND NOT EXISTS (SELECT 1 FROM jobs r WHERE r.app_id = j.app_id AND (r.state = 'running' OR (r.state = 'queued' AND r.id < j.id)))
		  ORDER BY j.run_at, j.id
		  FOR UPDATE OF j SKIP LOCKED
		  LIMIT 1
		)
		UPDATE jobs SET state = 'running', attempt = attempt + 1, lease_until = now() + $1::interval
		FROM next WHERE jobs.id = next.id
		RETURNING jobs.id, jobs.app_id, jobs.deployment_id, jobs.attempt`, jobLease)
	if err != nil {
		return jobRow{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[jobRow])
}

// Run works through the queue with the given number of workers until ctx ends.
func (e *Engine) Run(ctx context.Context, workers int) error {
	if err := os.MkdirAll(filepath.Join(e.DataDir, "sources"), 0o700); err != nil {
		return err
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for ctx.Err() == nil {
				j, err := e.claimJob(ctx)
				if err != nil {
					if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
						slog.Error("cannot claim a job", "error", err)
					}
					wait(ctx, time.Second)
					continue
				}
				e.runJob(ctx, j)
			}
		})
	}
	wg.Go(func() { e.scale(ctx) })
	wg.Go(func() { e.clean(ctx) })
	wg.Wait()
	return nil
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (e *Engine) runJob(parent context.Context, j jobRow) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() { // keep the lease; stop working if it was lost
		for {
			wait(ctx, jobLease/4)
			if ctx.Err() != nil {
				return
			}
			tag, err := e.Pool.Exec(ctx, `UPDATE jobs SET lease_until = now() + $3::interval WHERE id = $1 AND attempt = $2 AND state = 'running'`,
				j.ID, j.Attempt, jobLease)
			if err == nil && tag.RowsAffected() == 0 {
				cancel()
			}
		}
	}()
	err := e.deploy(ctx, j)
	// The parent may be shutting down, but the job must still be handed back.
	done, stop := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer stop()
	switch {
	case err == nil:
		_, err = e.Pool.Exec(done, `UPDATE jobs SET state = 'done', lease_until = NULL WHERE id = $1 AND attempt = $2`, j.ID, j.Attempt)
	case parent.Err() != nil:
		_, err = e.Pool.Exec(done, `
			UPDATE jobs SET state = 'queued', attempt = attempt - 1, lease_until = NULL WHERE id = $1 AND attempt = $2 AND state = 'running'`, j.ID, j.Attempt)
	default:
		// Failed rollouts are not errors here; this is the database or a bug.
		slog.Error("deployment interrupted", "deployment", j.DeploymentID, "attempt", j.Attempt, "error", err)
		var failed bool
		err = e.Pool.QueryRow(done, `
			UPDATE jobs SET state = CASE WHEN attempt >= max_attempts THEN 'failed' ELSE 'queued' END,
			  run_at = now() + make_interval(secs => 2 ^ attempt), lease_until = NULL, last_error = $3
			WHERE id = $1 AND attempt = $2 AND state = 'running' RETURNING state = 'failed'`, j.ID, j.Attempt, err.Error()).Scan(&failed)
		if err == nil && failed {
			_, err = e.Pool.Exec(done, `
				UPDATE deployments SET status = 'failed', error = 'internal error; see the control plane log', finished_at = now() WHERE id = $1`, j.DeploymentID)
		}
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Error("cannot update job", "job", j.ID, "error", err)
	}
}

type deployment struct {
	id, appID, kind, status string
	outcome                 *string
	cancel                  bool
	version                 string // whose image it runs: its own, unless it scales
	s                       frozen
}

type step struct {
	ID, Kind, State string
	NodeID          *string
	Slot            *int
}

func (e *Engine) load(ctx context.Context, id string) (d deployment, steps []step, err error) {
	var raw []byte
	d.id = id
	if err = e.Pool.QueryRow(ctx, `SELECT app_id, kind, status, outcome, cancel_requested, coalesce(version_id, id), config FROM deployments WHERE id = $1`, id).
		Scan(&d.appID, &d.kind, &d.status, &d.outcome, &d.cancel, &d.version, &raw); err != nil {
		return
	}
	if err = json.Unmarshal(raw, &d.s); err != nil {
		return
	}
	rows, err := e.Pool.Query(ctx, `SELECT id, kind, state, node_id, slot FROM deployment_steps WHERE deployment_id = $1 ORDER BY position`, id)
	if err != nil {
		return
	}
	steps, err = pgx.CollectRows(rows, pgx.RowToStructByPos[step])
	return
}

// deploy runs a deployment to its end. It returns an error only when it could
// not find out or record what happened, so that the job is retried.
func (e *Engine) deploy(ctx context.Context, j jobRow) error {
	d, steps, err := e.load(ctx, j.DeploymentID)
	if err != nil {
		return err
	}
	if len(steps) == 0 {
		if done, err := e.supersede(ctx, d); done || err != nil {
			return err
		}
		if err := e.plan(ctx, d); err != nil {
			return err
		}
	}
	for {
		d, steps, err := e.load(ctx, j.DeploymentID)
		if err != nil {
			return err
		}
		var next *step
		for i := range steps {
			if s := &steps[i]; s.State == "pending" || s.State == "ready" || s.State == "running" {
				next = s
				break
			}
		}
		if next == nil {
			return e.finish(ctx, d)
		}
		cleaning := next.Kind == "retire" && d.kind != "teardown"
		if d.cancel && d.outcome == nil && !cleaning {
			if err := e.fail(ctx, d, "cancelled"); err != nil {
				return err
			}
			continue
		}
		stepErr := e.execute(ctx, d, *next)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var internal *internalError
		if errors.As(stepErr, &internal) {
			return internal.err
		}
		if stepErr == nil {
			continue
		}
		if err := e.setState(ctx, next.ID, "failed", stepErr.Error()); err != nil {
			return err
		}
		if d.outcome != nil || cleaning { // a leftover container; the next rollout removes it
			if err := e.log(ctx, d.id, next.ID, "system", "Cleanup incomplete: "+stepErr.Error()); err != nil {
				return err
			}
			continue
		}
		if err := e.log(ctx, d.id, next.ID, "stderr", stepErr.Error()); err != nil {
			return err
		}
		if err := e.fail(ctx, d, stepErr.Error()); err != nil {
			return err
		}
	}
}

// internalError marks a failure of Harbour itself, not of the deployment.
type internalError struct{ err error }

func (e *internalError) Error() string { return e.err.Error() }

func internal(err error) error {
	if err == nil {
		return nil
	}
	return &internalError{err}
}

func (e *Engine) setState(ctx context.Context, stepID, state, message string) error {
	_, err := e.Pool.Exec(ctx, `
		UPDATE deployment_steps SET state = $2, error = nullif($3, ''), lease_until = NULL,
		  started_at = coalesce(started_at, now()),
		  finished_at = CASE WHEN $2 IN ('succeeded','failed','skipped') THEN now() END
		WHERE id = $1`, stepID, state, message)
	return err
}

// supersede skips a queued deployment when a newer one is already waiting.
func (e *Engine) supersede(ctx context.Context, d deployment) (bool, error) {
	if d.kind != "deploy" {
		return false, nil
	}
	tag, err := e.Pool.Exec(ctx, `
		UPDATE deployments SET status = 'superseded', finished_at = now()
		WHERE id = $1 AND EXISTS (
		  SELECT 1 FROM deployments n WHERE n.app_id = $2 AND n.number > deployments.number AND n.status = 'queued' AND n.kind = 'deploy')`, d.id, d.appID)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	e.removeSources(d.id)
	return true, nil
}

func (e *Engine) plan(ctx context.Context, d deployment) error {
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		var err error
		position := 0
		add := func(kind string, node *string, slot *int) {
			if err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO deployment_steps (deployment_id, position, kind, node_id, slot) VALUES ($1, $2, $3, $4, $5)`,
					d.id, position, kind, node, slot)
				position++
			}
		}
		switch d.kind {
		case "scale":
			if planErr := e.planScale(ctx, tx, &d, add); planErr != nil {
				return planErr
			}
		case "teardown":
			d.s.NodeIDs = nil
		default:
			if err := e.arrange(ctx, tx, &d); err != nil {
				return err
			}
			if len(d.s.NodeIDs) == 0 {
				_, err := tx.Exec(ctx, `UPDATE deployments SET outcome = 'failed', error = 'no server is available', started_at = now() WHERE id = $1`, d.id)
				return err
			}
			if d.kind == "deploy" {
				add("fetch", nil, nil)
				add("build", nil, nil) // the builder is chosen when the build starts
			}
			for slot := range d.s.NodeIDs {
				node := &d.s.NodeIDs[slot]
				add("start", node, &slot)
				add("promote", node, &slot)
				if slot == 0 && d.s.Strategy == "canary" && d.s.SoakSeconds > 0 {
					add("soak", node, &slot)
				}
			}
		}
		if err != nil {
			return err
		}
		if d.kind != "scale" {
			// Every server with containers to clean up. One that is offline is
			// cleaned once it is back; when the app itself is going, it comes last.
			rows, err := tx.Query(ctx, `
				SELECT n.id::text FROM nodes n
				WHERE n.id::text = ANY($2) OR (EXISTS (SELECT 1 FROM app_instances WHERE app_id = $1 AND node_id = n.id)
				  AND ($3 OR n.last_seen_at > now() - interval '45 seconds'))
				ORDER BY coalesce(n.last_seen_at > now() - interval '45 seconds', false) DESC, n.position, n.id`, d.appID, d.s.NodeIDs, d.kind == "teardown")
			if err != nil {
				return err
			}
			nodes, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			for i := range nodes {
				add("retire", &nodes[i], nil)
			}
		}
		if err != nil {
			return err
		}
		config, err := json.Marshal(d.s)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE deployments SET started_at = now(), config = $2 WHERE id = $1`, d.id, config)
		return err
	})
}

// fail ends the forward plan and adds the steps that clean up after it.
func (e *Engine) fail(ctx context.Context, d deployment, reason string) error {
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		var promoted bool
		// Read the request again: d was loaded before the step that failed.
		if err := tx.QueryRow(ctx, `
			SELECT cancel_requested, EXISTS (SELECT 1 FROM app_instances WHERE deployment_id = $1 AND state = 'live')
			FROM deployments WHERE id = $1 FOR UPDATE`, d.id).Scan(&d.cancel, &promoted); err != nil {
			return err
		}
		outcome, status := "failed", "rolling_out"
		restore := promoted && d.kind != "teardown" && (d.s.FailurePolicy == "rollback" || d.cancel)
		if restore {
			outcome, status = "rolled_back", "rolling_back"
		}
		if d.cancel {
			outcome = "cancelled"
		}
		if _, err := tx.Exec(ctx, `UPDATE deployments SET outcome = $2, status = $3, error = $4 WHERE id = $1`, d.id, outcome, status, reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deployment_steps SET state = 'skipped', lease_until = NULL WHERE deployment_id = $1 AND state IN ('pending','ready','running')`, d.id); err != nil {
			return err
		}
		if d.kind == "teardown" {
			return nil
		}
		if restore {
			if _, err := tx.Exec(ctx, `
				INSERT INTO deployment_steps (deployment_id, position, kind)
				SELECT $1, max(position) + 1, 'restore' FROM deployment_steps WHERE deployment_id = $1`, d.id); err != nil {
				return err
			}
		}
		// Clean up only where this deployment got as far as starting.
		_, err := tx.Exec(ctx, `
			INSERT INTO deployment_steps (deployment_id, position, kind, node_id)
			SELECT $1, (SELECT max(position) FROM deployment_steps WHERE deployment_id = $1) + row_number() OVER (ORDER BY min(position)), 'retire', node_id
			FROM deployment_steps WHERE deployment_id = $1 AND kind = 'start' AND started_at IS NOT NULL GROUP BY node_id`, d.id)
		return err
	})
}

func (e *Engine) removeSources(id string) {
	for _, p := range []string{e.UploadPath(id), e.contextPath(id)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cannot remove source", "path", p, "error", err)
		}
	}
}

func (e *Engine) finish(ctx context.Context, d deployment) error {
	e.removeSources(d.id)
	status := "succeeded"
	if d.outcome != nil {
		status = *d.outcome
	}
	if d.kind == "teardown" && status == "succeeded" {
		return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `
				INSERT INTO removed_repositories (repository)
				SELECT DISTINCT regexp_replace(image_ref, ':[0-9]+$', '') FROM deployments WHERE app_id = $1 AND image_ref IS NOT NULL
				ON CONFLICT DO NOTHING`, d.appID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `DELETE FROM apps WHERE id = $1`, d.appID)
			return err
		})
	}
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		if d.kind == "scale" && status == "succeeded" { // the next deployment starts with these limits
			if _, err := tx.Exec(ctx, `
				UPDATE apps SET raised_memory_mb = CASE WHEN $2::bigint > $3::bigint THEN $2 END,
				  raised_cpu_millis = CASE WHEN $4::bigint > $5::bigint THEN $4 END WHERE id = $1`,
				d.appID, d.s.MemoryMB, d.s.BaseMemoryMB, d.s.CPUMillis, d.s.BaseCPUMillis); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE deployments SET status = $2, finished_at = now() WHERE id = $1`, d.id, status); err != nil {
			return err
		}
		// Keep variables only for versions that still run.
		_, err := tx.Exec(ctx, `
			UPDATE deployments d SET env_enc = NULL WHERE app_id = $1 AND env_enc IS NOT NULL AND finished_at IS NOT NULL
			  AND NOT EXISTS (SELECT 1 FROM app_instances WHERE deployment_id = d.id AND state = 'live')`, d.appID)
		return err
	})
}

func (e *Engine) setStatus(ctx context.Context, id, status string) error {
	_, err := e.Pool.Exec(ctx, `UPDATE deployments SET status = $2 WHERE id = $1`, id, status)
	return err
}

// execute runs one step, here or on its server, and waits for the result.
func (e *Engine) execute(ctx context.Context, d deployment, s step) error {
	switch s.Kind {
	case "fetch":
		if err := e.setStatus(ctx, d.id, "fetching"); err != nil {
			return internal(err)
		}
		if err := e.setState(ctx, s.ID, "running", ""); err != nil {
			return internal(err)
		}
		if err := e.fetch(ctx, d, s); err != nil {
			return err
		}
	case "promote":
		if err := e.promote(ctx, d, *s.Slot); err != nil {
			return internal(err)
		}
	case "release":
		if _, err := e.Pool.Exec(ctx, `UPDATE app_instances SET state = 'retired' WHERE app_id = $1 AND slot = $2 AND state = 'live'`, d.appID, *s.Slot); err != nil {
			return internal(err)
		}
	case "restore":
		if err := e.restore(ctx, d); err != nil {
			return internal(err)
		}
		if err := e.log(ctx, d.id, s.ID, "system", "Traffic is back on the previous version"); err != nil {
			return internal(err)
		}
	default:
		return e.remote(ctx, d, s)
	}
	return internal(e.setState(ctx, s.ID, "succeeded", ""))
}

// promote sends traffic to the new container of one copy instead of the old one.
func (e *Engine) promote(ctx context.Context, d deployment, slot int) error {
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `
			SELECT id FROM app_instances WHERE app_id = $1 AND slot = $2 AND deployment_id = $3 AND state IN ('healthy','live')
			ORDER BY state = 'healthy' DESC LIMIT 1`, d.appID, slot, d.version).Scan(&id) // live: this step was interrupted
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no healthy container to promote as copy %d", slot+1)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE app_instances SET state = 'retired', retired_by = $4 WHERE app_id = $1 AND slot = $2 AND state = 'live' AND id <> $3`,
			d.appID, slot, id, d.id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE app_instances SET state = 'live' WHERE id = $1`, id)
		return err
	})
}

// restore undoes every promotion. The old containers are still running.
func (e *Engine) restore(ctx context.Context, d deployment) error {
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE app_instances SET state = 'failed' WHERE deployment_id = $1 AND state = 'live'`, d.id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE app_instances SET state = 'live', retired_by = NULL WHERE retired_by = $1 AND state = 'retired'`, d.id)
		return err
	})
}

// remote hands a step to an agent and waits for it to finish.
func (e *Engine) remote(ctx context.Context, d deployment, s step) error {
	if s.State == "pending" {
		switch s.Kind {
		case "build":
			if err := e.setStatus(ctx, d.id, "building"); err != nil {
				return internal(err)
			}
			err := e.Pool.QueryRow(ctx, `
				UPDATE deployment_steps SET node_id = (
				  SELECT id FROM nodes n WHERE is_builder AND disabled_at IS NULL AND last_seen_at > now() - interval '45 seconds'
				  ORDER BY (SELECT count(*) FROM deployment_steps b WHERE b.node_id = n.id AND b.kind = 'build' AND b.state IN ('ready','running')), name LIMIT 1)
				WHERE id = $1 RETURNING node_id`, s.ID).Scan(&s.NodeID)
			if err != nil {
				return internal(err)
			}
			if s.NodeID == nil {
				return errors.New("no build server is online")
			}
		case "start":
			if d.outcome == nil {
				if err := e.setStatus(ctx, d.id, "rolling_out"); err != nil {
					return internal(err)
				}
			}
			// Remember the container before it exists, so that it is found and
			// removed even if its server disappears now.
			if _, err := e.Pool.Exec(ctx, `
				INSERT INTO app_instances (app_id, node_id, deployment_id, slot, state) SELECT $1, $2, $3, $4, 'starting'
				WHERE NOT EXISTS (SELECT 1 FROM app_instances WHERE node_id = $2 AND deployment_id = $3 AND slot = $4 AND state = 'starting')`,
				d.appID, *s.NodeID, d.version, *s.Slot); err != nil {
				return internal(err)
			}
		case "retire":
			if d.outcome == nil && d.kind != "scale" { // stop routing to anything this rollout replaced
				if _, err := e.Pool.Exec(ctx, `
					UPDATE app_instances SET state = 'retired' WHERE app_id = $1 AND state = 'live' AND (deployment_id <> $2 OR $3)`,
					d.appID, d.id, d.kind == "teardown"); err != nil {
					return internal(err)
				}
			}
		}
		if _, err := e.Pool.Exec(ctx, `UPDATE deployment_steps SET state = 'ready', started_at = now() WHERE id = $1 AND state = 'pending'`, s.ID); err != nil {
			return internal(err)
		}
	}
	for {
		wait(ctx, pollInterval)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var state string
		var message *string
		var unclaimed, cancelled bool
		err := e.Pool.QueryRow(ctx, `
			WITH expired AS (
			  UPDATE deployment_steps SET state = CASE WHEN attempt < max_attempts THEN 'ready' ELSE 'failed' END,
			    started_at = now(), lease_until = NULL, error = CASE WHEN attempt < max_attempts THEN NULL ELSE 'the server stopped responding' END
			  WHERE id = $1 AND state = 'running' AND lease_until < now())
			SELECT s.state, s.error, s.state = 'ready' AND s.started_at < now() - $2::interval, d.cancel_requested AND d.outcome IS NULL
			FROM deployment_steps s JOIN deployments d ON d.id = s.deployment_id WHERE s.id = $1`, s.ID, time.Duration(e.config().Rollout.OfflineSeconds)*time.Second).
			Scan(&state, &message, &unclaimed, &cancelled)
		if err != nil {
			return internal(err)
		}
		switch {
		case state == "succeeded":
			return nil
		case state == "failed":
			if message == nil {
				return errors.New("step failed")
			}
			return errors.New(*message)
		case unclaimed:
			return errors.New("the server is offline")
		case state == "ready" && cancelled:
			return errors.New("cancelled")
		}
	}
}

func (e *Engine) fetch(ctx context.Context, d deployment, s step) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	say := func(line string) {
		if err := e.log(ctx, d.id, s.ID, "stdout", line); err != nil {
			slog.Warn("cannot write log", "error", err)
		}
	}
	out, err := os.OpenFile(e.contextPath(d.id), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return internal(err)
	}
	defer out.Close()

	var sourceType string
	var upload bool
	var gitURL, branch *string
	var sealed []byte
	if err := e.Pool.QueryRow(ctx, `SELECT a.source_type, a.git_url, a.git_branch, d.env_enc, d.trigger = 'upload' FROM apps a JOIN deployments d ON d.app_id = a.id WHERE d.id = $1`, d.id).
		Scan(&sourceType, &gitURL, &branch, &sealed, &upload); err != nil {
		return internal(err)
	}
	env, err := e.Apps.Variables(ctx, sealed, d.appID)
	if err != nil {
		return internal(err)
	}
	c := e.config()
	limits := source.Limits{Bytes: c.Builds.MaxSourceMB << 20, Files: c.Builds.MaxSourceFiles}
	options := source.Options{Folder: d.s.Folder, Dockerfile: d.s.Dockerfile, Start: d.s.StartCommand, Env: env}
	var info source.Info
	if upload {
		f, err := os.Open(e.UploadPath(d.id))
		if err != nil {
			return errors.New("the uploaded file is missing; upload it again")
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return internal(err)
		}
		if info, err = source.PackZip(out, f, st.Size(), options, limits); err != nil {
			return err
		}
	} else {
		var repo, token string
		if sourceType == "github" {
			if repo, token, err = e.GitHubSource(ctx, d.appID); err != nil {
				return err
			}
		} else {
			repo = *gitURL
			if token, err = e.Apps.GitToken(ctx, d.appID); err != nil {
				return err
			}
		}
		dir, err := os.MkdirTemp(e.DataDir, "clone-")
		if err != nil {
			return internal(err)
		}
		defer os.RemoveAll(dir)
		name := ""
		if branch != nil {
			name = *branch
		}
		say("Cloning " + repo)
		commit, err := (&source.Git{AllowPrivate: c.AllowPrivate}).Clone(ctx, filepath.Join(dir, "src"), repo, name, "", token, say)
		if err != nil {
			return err
		}
		say(fmt.Sprintf("At %.10s %s", commit.SHA, commit.Message))
		if _, err := e.Pool.Exec(ctx, `UPDATE deployments SET commit_sha = $2, commit_message = $3 WHERE id = $1`, d.id, commit.SHA, commit.Message); err != nil {
			return internal(err)
		}
		if info, err = source.PackDir(out, filepath.Join(dir, "src"), options, limits); err != nil {
			return err
		}
	}
	found := "Detected " + info.Framework
	if info.Folder != "" {
		found += " in the folder " + info.Folder
	}
	if info.Detail != "" {
		found += ". " + info.Detail
	}
	say(found)
	for _, warning := range info.Warnings {
		for line := range strings.Lines(warning) {
			if err := e.log(ctx, d.id, s.ID, "stderr", strings.TrimRight(line, "\n")); err != nil {
				slog.Warn("cannot write log", "error", err)
			}
		}
	}
	if _, err := e.Pool.Exec(ctx, `UPDATE deployments SET framework = $2, config = config || jsonb_build_object('exposedPort', $3::int) WHERE id = $1`, d.id, info.Framework, info.Port); err != nil {
		return internal(err)
	}
	return internal(out.Close())
}
