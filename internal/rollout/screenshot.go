package rollout

import (
	"bytes"
	"context"
	"errors"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/jackc/pgx/v5"
)

// WantScreenshot picks an app on the server that needs a new picture: after a
// deployment, and once a day because content changes too. An attempt that
// fails is repeated twice.
func (e *Engine) WantScreenshot(ctx context.Context, nodeID string) (*agentapi.ScreenshotRequest, error) {
	if !e.config().General.Screenshots {
		return nil, nil
	}
	r := agentapi.ScreenshotRequest{NodeID: nodeID}
	var hostname string
	err := e.Pool.QueryRow(ctx, `
		WITH next AS (
		  SELECT i.app_id, i.deployment_id, i.container_id, a.hostname
		  FROM app_instances i JOIN apps a ON a.id = i.app_id JOIN deployments d ON d.id = i.deployment_id
		  LEFT JOIN app_screenshots s ON s.app_id = i.app_id
		  WHERE i.node_id = $1 AND i.state = 'live' AND i.container_id IS NOT NULL AND a.deleting_at IS NULL AND d.finished_at IS NOT NULL
		    AND NOT EXISTS (SELECT 1 FROM deployments WHERE app_id = i.app_id AND kind <> 'scale' AND started_at IS NOT NULL AND finished_at IS NULL)
		    AND (s.app_id IS NULL OR s.version_id <> i.deployment_id OR s.tried_at < now() - interval '1 day'
		      OR (NOT s.done AND s.attempts < 3 AND s.tried_at < now() - interval '1 minute'))
		  ORDER BY s.tried_at NULLS FIRST, i.slot LIMIT 1
		), claimed AS (
		  INSERT INTO app_screenshots AS s (app_id, version_id) SELECT app_id, deployment_id FROM next
		  ON CONFLICT (app_id) DO UPDATE SET version_id = excluded.version_id, tried_at = now(), done = false,
		    attempts = CASE WHEN s.version_id = excluded.version_id AND NOT s.done THEN s.attempts + 1 ELSE 1 END
		  -- Another server may have been asked meanwhile.
		  WHERE s.version_id <> excluded.version_id OR s.tried_at < now() - interval '1 minute'
		  RETURNING app_id
		)
		SELECT next.app_id, next.deployment_id, next.container_id, next.hostname FROM next JOIN claimed USING (app_id)`, nodeID).
		Scan(&r.AppID, &r.DeploymentID, &r.ContainerID, &hostname)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.URL = e.Apps.Address(hostname) + "/"
	return &r, nil
}

// SaveScreenshot stores what a server that runs the app sent.
func (e *Engine) SaveScreenshot(ctx context.Context, nodeID string, s agentapi.Screenshot) error {
	if len(s.Image) == 0 {
		s.Image = nil
	} else if len(s.Image) > agentapi.MaxScreenshot || !bytes.HasPrefix(s.Image, []byte("\xff\xd8\xff")) {
		return apperr.Invalid("a screenshot must be a JPEG of up to 1 MB")
	}
	tag, err := e.Pool.Exec(ctx, `
		UPDATE app_screenshots SET image = $4, taken_at = now(), done = true
		WHERE app_id::text = $1 AND version_id::text = $2
		  AND EXISTS (SELECT 1 FROM app_instances WHERE app_id = app_screenshots.app_id AND node_id = $3)`, s.AppID, s.DeploymentID, nodeID, s.Image)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrGone
	}
	return err
}

func (e *Engine) Screenshot(ctx context.Context, appID string) (image []byte, err error) {
	err = e.Pool.QueryRow(ctx, `SELECT image FROM app_screenshots WHERE app_id = $1 AND image IS NOT NULL`, appID).Scan(&image)
	return image, apperr.FromDB(err)
}
