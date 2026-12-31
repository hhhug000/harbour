package rollout

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/jackc/pgx/v5"
)

// credentials returns the login for an image, unless it is kept in a registry
// that is no longer the one in the settings.
func (e *Engine) credentials(image string) agentapi.Credentials {
	b := e.config().Builds
	server, _, _ := strings.Cut(b.Registry, "/")
	if from, _, _ := strings.Cut(image, "/"); from != server {
		return agentapi.Credentials{Server: from}
	}
	return agentapi.Credentials{Server: server, Username: b.RegistryUsername, Password: b.RegistryPassword}
}

// NextTask claims a ready step for a node. It returns nil when there is none.
func (e *Engine) NextTask(ctx context.Context, nodeID string) (*agentapi.Task, error) {
	t := agentapi.Task{NodeID: nodeID}
	var kind, deploymentID string
	err := e.Pool.QueryRow(ctx, `
		UPDATE deployment_steps s SET state = 'running', attempt = s.attempt + 1, lease_until = now() + $2::interval
		FROM deployments d
		WHERE d.id = s.deployment_id AND s.id = (
		  SELECT id FROM deployment_steps WHERE node_id = $1 AND state = 'ready' ORDER BY started_at FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING s.id, s.attempt, s.kind, coalesce(s.slot, 0), d.id, coalesce(d.version_id, d.id), d.app_id`, nodeID, agentapi.LeaseDuration).
		Scan(&t.StepID, &t.Attempt, &kind, &t.Slot, &deploymentID, &t.DeploymentID, &t.AppID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := e.describe(ctx, &t, kind, deploymentID); err != nil {
		// Without this the step would sit until its lease ran out.
		return nil, errors.Join(err, e.setState(ctx, t.StepID, "failed", "cannot prepare this step; see the control plane log"))
	}
	return &t, nil
}

// describe fills in what a step of the given deployment asks for. Scaling runs
// another deployment's version, so t.DeploymentID may differ.
func (e *Engine) describe(ctx context.Context, t *agentapi.Task, kind, deploymentID string) error {
	var raw, sealed []byte
	var number int
	var ref, digest *string
	if err := e.Pool.QueryRow(ctx, `SELECT config, coalesce(number, 0), image_ref, image_digest, env_enc FROM deployments WHERE id = $1`, deploymentID).
		Scan(&raw, &number, &ref, &digest, &sealed); err != nil {
		return err
	}
	var s frozen
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	if s.PIDs == 0 { // queued before an update
		s.PIDs, s.LogMB = 512, 30
	}
	switch kind {
	case "build":
		// Recorded now, in case the registry is changed during the build.
		b := e.config().Builds
		repository := b.Registry + "/harbour/" + t.AppID
		if _, err := e.Pool.Exec(ctx, `UPDATE deployments SET image_ref = $2 WHERE id = $1`, deploymentID, repository); err != nil {
			return err
		}
		env, err := e.Apps.Variables(ctx, sealed, t.AppID)
		if err != nil {
			return err
		}
		t.Build = &agentapi.Build{
			Image: fmt.Sprintf("%s:%d", repository, number), Dockerfile: cmp.Or(s.Dockerfile, "Dockerfile"), Env: env, Port: s.ExposedPort, Registry: e.credentials(repository),
			MemoryMB: b.MemoryMB, CPUMillis: b.CPUMillis, PIDs: b.PIDs, TimeoutSeconds: b.TimeoutMinutes * 60,
		}
	case "start":
		if ref == nil || digest == nil {
			return errors.New("deployment has no image")
		}
		env, err := e.Apps.Variables(ctx, sealed, t.AppID)
		if err != nil {
			return err
		}
		t.Start = &agentapi.Start{
			Image: *ref + "@" + *digest, Registry: e.credentials(*ref), Env: env, ContainerPort: s.ContainerPort,
			MemoryMB: s.MemoryMB, CPUMillis: s.CPUMillis, PIDs: s.PIDs, LogMB: s.LogMB,
			HealthPath: s.HealthPath, TimeoutSeconds: s.HealthTimeout,
		}
	case "soak":
		t.Soak = &agentapi.Soak{HealthPath: s.HealthPath, Seconds: s.SoakSeconds}
		return e.Pool.QueryRow(ctx, `SELECT container_id, host_port FROM app_instances WHERE deployment_id = $1 AND slot = $2 AND state = 'live'`,
			t.DeploymentID, t.Slot).Scan(&t.Soak.ContainerID, &t.Soak.HostPort)
	case "retire":
		t.Retire = &agentapi.Retire{DrainSeconds: e.config().Rollout.DrainSeconds}
		rows, err := e.Pool.Query(ctx, `SELECT container_id FROM app_instances WHERE app_id = $1 AND node_id = $2 AND state = 'live' AND container_id IS NOT NULL`,
			t.AppID, t.NodeID)
		if err != nil {
			return err
		}
		if t.Retire.Keep, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
	case "resize":
		t.Resize = &agentapi.Resize{MemoryMB: s.MemoryMB, CPUMillis: s.CPUMillis}
		return e.Pool.QueryRow(ctx, `SELECT container_id FROM app_instances WHERE app_id = $1 AND slot = $2 AND node_id = $3 AND state = 'live'`,
			t.AppID, t.Slot, t.NodeID).Scan(&t.Resize.ContainerID)
	default:
		return fmt.Errorf("step %q does not run on a server", kind)
	}
	return nil
}

// Progress extends a step's lease and stores log lines. The attempt number
// keeps an agent that lost its lease from touching the retry.
func (e *Engine) Progress(ctx context.Context, nodeID, stepID string, p agentapi.Progress) (cancel bool, err error) {
	var deploymentID string
	err = e.Pool.QueryRow(ctx, `
		UPDATE deployment_steps s SET lease_until = now() + $4::interval
		FROM deployments d
		WHERE d.id = s.deployment_id AND s.id::text = $1 AND s.node_id = $2 AND s.attempt = $3 AND s.state = 'running'
		RETURNING d.id, d.cancel_requested AND d.outcome IS NULL AND s.kind <> 'retire'`,
		stepID, nodeID, p.Attempt, agentapi.LeaseDuration).Scan(&deploymentID, &cancel)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrGone
	}
	if err != nil || len(p.Lines) == 0 {
		return cancel, err
	}
	_, err = e.Pool.CopyFrom(ctx, pgx.Identifier{"deployment_logs"}, []string{"deployment_id", "step_id", "stream", "line"},
		pgx.CopyFromSlice(len(p.Lines), func(i int) ([]any, error) {
			l := p.Lines[i]
			return []any{deploymentID, stepID, l.Stream, strings.ReplaceAll(l.Line, "\x00", "")}, nil
		}))
	return cancel, err
}

// Complete records an agent's result.
func (e *Engine) Complete(ctx context.Context, nodeID, stepID string, r agentapi.Result) error {
	return pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error {
		state := "succeeded"
		if r.Error != "" {
			state = "failed"
		}
		var kind, deploymentID, versionID, appID string
		var slot int
		var raw []byte
		err := tx.QueryRow(ctx, `
			UPDATE deployment_steps s SET state = $4, error = nullif($5, ''), finished_at = now(), lease_until = NULL
			FROM deployments d
			WHERE d.id = s.deployment_id AND s.id::text = $1 AND s.node_id = $2 AND s.attempt = $3 AND s.state = 'running'
			RETURNING s.kind, coalesce(s.slot, 0), d.id, coalesce(d.version_id, d.id), d.app_id, d.config`, stepID, nodeID, r.Attempt, state, strings.ToValidUTF8(r.Error, "?")).
			Scan(&kind, &slot, &deploymentID, &versionID, &appID, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGone
		}
		if err != nil || state == "failed" {
			return err
		}
		var s frozen
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		switch kind {
		case "build":
			_, err = tx.Exec(ctx, `UPDATE deployments SET image_digest = $2 WHERE id = $1`, deploymentID, r.Digest)
		case "start":
			// An earlier attempt may have left a row; the agent removed its container.
			if _, err = tx.Exec(ctx, `DELETE FROM app_instances WHERE deployment_id = $1 AND node_id = $2 AND slot = $3 AND state <> 'live'`,
				versionID, nodeID, slot); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO app_instances (app_id, node_id, deployment_id, slot, container_id, host_port, memory_mb, cpu_millis, state)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'healthy')`,
				appID, nodeID, versionID, slot, r.ContainerID, r.HostPort, s.MemoryMB, s.CPUMillis)
		case "resize":
			_, err = tx.Exec(ctx, `UPDATE app_instances SET memory_mb = $3, cpu_millis = $4 WHERE app_id = $1 AND slot = $2 AND state = 'live'`,
				appID, slot, s.MemoryMB, s.CPUMillis)
		case "retire":
			_, err = tx.Exec(ctx, `DELETE FROM app_instances WHERE app_id = $1 AND node_id = $2 AND state <> 'live'`, appID, nodeID)
		}
		return err
	})
}

// Source opens the build context for the agent that is building it.
func (e *Engine) Source(ctx context.Context, nodeID, stepID string, attempt int) (*os.File, error) {
	var id string
	err := e.Pool.QueryRow(ctx, `
		SELECT deployment_id FROM deployment_steps
		WHERE id::text = $1 AND node_id = $2 AND attempt = $3 AND kind = 'build' AND state = 'running'`, stepID, nodeID, attempt).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrGone
	}
	if err != nil {
		return nil, err
	}
	return os.Open(e.contextPath(id))
}

// Routes returns every live hostname and its upstreams.
func (e *Engine) Routes(ctx context.Context) (agentapi.Routes, error) {
	r := agentapi.Routes{Hosts: map[string][]string{}}
	rows, err := e.Pool.Query(ctx, `
		SELECT a.hostname, n.advertise_addr, i.host_port
		FROM app_instances i JOIN apps a ON a.id = i.app_id JOIN nodes n ON n.id = i.node_id
		WHERE i.state = 'live' AND n.advertise_addr IS NOT NULL ORDER BY 1, n.name, 3`)
	if err != nil {
		return r, err
	}
	var host string
	var addr netip.Addr
	var port int
	h := sha256.New()
	_, err = pgx.ForEachRow(rows, []any{&host, &addr, &port}, func() error {
		up := "http://" + netip.AddrPortFrom(addr.Unmap(), uint16(port)).String()
		r.Hosts[host] = append(r.Hosts[host], up)
		fmt.Fprintln(h, host, up)
		return nil
	})
	if err != nil {
		return r, err
	}
	c := e.config()
	for _, route := range c.General.Routes {
		r.Hosts[route.Host] = []string{route.Target}
		fmt.Fprintln(h, route.Host, route.Target)
	}
	r.Dashboard, r.TrustedProxies = c.PublicURL.Hostname(), c.General.TrustedProxies
	fmt.Fprintln(h, r.Dashboard, r.TrustedProxies)
	r.Version = hex.EncodeToString(h.Sum(nil)[:16])
	return r, nil
}

// WaitRoutes returns once the routes differ from version, or after a while.
func (e *Engine) WaitRoutes(ctx context.Context, version string) (agentapi.Routes, error) {
	for deadline := time.Now().Add(agentapi.PollTimeout); ; {
		r, err := e.Routes(ctx)
		if err != nil || r.Version != version || time.Now().After(deadline) {
			return r, err
		}
		wait(ctx, pollInterval)
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
	}
}
