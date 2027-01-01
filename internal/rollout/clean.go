package rollout

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/registry"
	"github.com/jackc/pgx/v5"
)

const (
	cleanInterval = time.Minute
	cleanRetry    = 30 * time.Minute // after the registry refused or did not answer
)

// oldImages lists images nobody needs: not running, not from the newest
// deployment, and not among the last $2 versions that were deployed
// successfully. Only the registry $1 is considered.
const oldImages = `
	SELECT app_id, repository, digest FROM (
	  SELECT *, rank() OVER (PARTITION BY app_id ORDER BY worked DESC NULLS LAST) AS age, max(newest) OVER (PARTITION BY app_id) AS last
	  FROM (
	    SELECT app_id, regexp_replace(image_ref, ':[0-9]+$', '') AS repository, image_digest AS digest,
	      max(number) AS newest, max(number) FILTER (WHERE status = 'succeeded') AS worked,
	      bool_or(EXISTS (SELECT 1 FROM app_instances WHERE deployment_id = d.id)) AS used
	    FROM deployments d
	    WHERE image_digest IS NOT NULL AND image_removed_at IS NULL AND split_part(image_ref, '/', 1) = $1
	    GROUP BY 1, 2, 3) images) ranked
	WHERE NOT used AND newest < last AND (worked IS NULL OR age > $2)
	  AND NOT EXISTS (SELECT 1 FROM deployments WHERE app_id = ranked.app_id AND finished_at IS NULL)`

// clean deletes images from the registry that are no longer needed.
func (e *Engine) clean(ctx context.Context) {
	for ctx.Err() == nil {
		pause := cleanInterval
		err := e.CleanRegistry(ctx)
		if ctx.Err() != nil {
			return
		}
		problem := ""
		if err != nil {
			slog.Warn("cannot delete old images from the registry", "error", err)
			problem, pause = err.Error(), cleanRetry
		}
		e.cleanProblem.Store(&problem)
		before := e.config().Builds
		for waited := time.Duration(0); waited < pause && ctx.Err() == nil; waited += cleanInterval {
			wait(ctx, cleanInterval)
			if now := e.config().Builds; now.Registry != before.Registry || now.RegistryURL != before.RegistryURL ||
				now.RegistryUsername != before.RegistryUsername || now.RegistryPassword != before.RegistryPassword {
				break // perhaps it works now
			}
		}
	}
}

// CleanProblem says why old images could not be deleted, or nothing.
func (e *Engine) CleanProblem() string {
	if p := e.cleanProblem.Load(); p != nil {
		return *p
	}
	return ""
}

// registry returns the registry in the settings and its host in image names.
func (e *Engine) registry() (*registry.Client, string) {
	b := e.config().Builds
	host, _, _ := strings.Cut(b.Registry, "/")
	if host == "" {
		return nil, ""
	}
	base := &url.URL{Scheme: "https", Host: host}
	if name := base.Hostname(); config.IsLocalhost(name) || strings.HasPrefix(name, "127.") {
		base.Scheme = "http" // as Docker does
	}
	if b.RegistryURL != "" {
		if u, err := url.Parse(b.RegistryURL); err == nil {
			base = u
		}
	}
	return &registry.Client{Base: base, Username: b.RegistryUsername, Password: b.RegistryPassword}, host
}

// CleanRegistry does everything there is to clean now.
func (e *Engine) CleanRegistry(ctx context.Context) error {
	reg, host := e.registry()
	if reg == nil {
		return nil
	}
	rows, err := e.Pool.Query(ctx, `SELECT repository FROM removed_repositories WHERE split_part(repository, '/', 1) = $1`, host)
	if err != nil {
		return err
	}
	gone, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, repository := range gone {
		if err := reg.DeleteAll(ctx, strings.TrimPrefix(repository, host+"/")); err != nil {
			return err
		}
		if _, err := e.Pool.Exec(ctx, `DELETE FROM removed_repositories WHERE repository = $1`, repository); err != nil {
			return err
		}
		slog.Info("deleted a removed project's images", "repository", repository)
	}
	rows, err = e.Pool.Query(ctx, `SELECT DISTINCT app_id::text FROM (`+oldImages+`) old`, host, e.config().Builds.KeepVersions)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := e.cleanApp(ctx, reg, host, id); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) cleanApp(ctx context.Context, reg *registry.Client, host, appID string) error {
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		// Nothing can be deployed while this is locked, so an image cannot be
		// put to use again between the check and its removal.
		err := tx.QueryRow(ctx, `SELECT id::text FROM apps WHERE id = $1 FOR UPDATE SKIP LOCKED`, appID).Scan(&appID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // busy; next time
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT repository, digest FROM (`+oldImages+`) old WHERE app_id = $3 LIMIT 20`, host, e.config().Builds.KeepVersions, appID)
		if err != nil {
			return err
		}
		type image struct{ Repository, Digest string }
		images, err := pgx.CollectRows(rows, pgx.RowToStructByPos[image])
		if err != nil {
			return err
		}
		for _, i := range images {
			if err := reg.Delete(ctx, strings.TrimPrefix(i.Repository, host+"/"), i.Digest); err != nil {
				return err // what is gone already is no problem the next time
			}
			if _, err := tx.Exec(ctx, `
				UPDATE deployments SET image_removed_at = now()
				WHERE app_id = $1 AND image_digest = $2 AND regexp_replace(image_ref, ':[0-9]+$', '') = $3`, appID, i.Digest, i.Repository); err != nil {
				return err
			}
		}
		if len(images) > 0 {
			slog.Info("deleted old images", "app", appID, "images", len(images))
		}
		return nil
	})
}
