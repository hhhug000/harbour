package rollout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/hhhug000/harbour/internal/settings"
	"github.com/jackc/pgx/v5"
)

const (
	scaleInterval = 5 * time.Second
	scaleRetry    = 5 * time.Minute  // before trying again after scaling failed
	cleanAfter    = time.Minute      // from the last change to removing leftovers
	moveRetry     = 30 * time.Second // the same when a server is lost
)

// lostAfter is how long a server must be silent before its copies are moved.
func (e *Engine) lostAfter() time.Duration {
	return max(20*time.Second, time.Duration(e.config().Rollout.OfflineSeconds)*time.Second)
}

// bounds returns the fewest and most copies of an app that may use this many
// servers. Without a limit of its own, it gets one copy per server.
func bounds(z settings.Scaling, multi bool, low, high *int, servers int) (int, int) {
	if !multi {
		return 1, 1
	}
	lo, hi := z.MinCopies, z.MaxCopies
	if hi == 0 {
		hi = max(1, servers)
	}
	if high != nil {
		hi = *high
		lo = min(lo, hi)
	}
	if low != nil {
		lo = *low
	}
	return lo, max(lo, hi)
}

// servers counts the servers an app may use, including any that are offline
// for now: the number of copies must not follow every outage.
func servers(ctx context.Context, tx pgx.Tx, appID string) (n int, err error) {
	err = tx.QueryRow(ctx, `
		SELECT CASE WHEN EXISTS (SELECT 1 FROM app_nodes WHERE app_id = $1)
		  THEN (SELECT count(*) FROM app_nodes WHERE app_id = $1)
		  ELSE (SELECT count(*) FROM nodes WHERE accepts_apps AND disabled_at IS NULL) END`, appID).Scan(&n)
	return n, err
}

// copyRow is a live copy of an app.
type copyRow struct {
	Slot        int
	NodeID      string
	NodeName    string
	Lost        bool
	CPUs        *int
	ContainerID string
	MemoryMB    int64
	CPUMillis   int64 // as configured
	VersionID   string
	Number      int
}

// limit is the CPU the copy can really use on its server.
func (c copyRow) limit() int64 {
	if c.CPUs == nil {
		return c.CPUMillis
	}
	return min(c.CPUMillis, int64(*c.CPUs)*1000)
}

func (e *Engine) copies(ctx context.Context, q querier, appID string) ([]copyRow, error) {
	rows, err := q.Query(ctx, `
		SELECT i.slot, n.id::text, n.name, coalesce(n.last_seen_at < now() - $2::interval, true), n.cpus,
		       coalesce(i.container_id, ''), i.memory_mb, i.cpu_millis, d.id::text, d.number
		FROM app_instances i JOIN nodes n ON n.id = i.node_id JOIN deployments d ON d.id = i.deployment_id
		WHERE i.app_id = $1 AND i.state = 'live' ORDER BY i.slot`, appID, e.lostAfter())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[copyRow])
}

// arrange decides how many copies a deployment starts, where, and with which
// limits. A new version takes over the size the old one had grown to.
func (e *Engine) arrange(ctx context.Context, tx pgx.Tx, d *deployment) error {
	var multi bool
	var low, high *int
	var memory, cpu *int64
	var live int
	if err := tx.QueryRow(ctx, `
		SELECT multi_server, min_copies, max_copies, raised_memory_mb, raised_cpu_millis,
		       (SELECT count(*) FROM app_instances WHERE app_id = $1 AND state = 'live')
		FROM apps WHERE id = $1`, d.appID).Scan(&multi, &low, &high, &memory, &cpu, &live); err != nil {
		return err
	}
	z := e.config().Scaling
	if d.s.BaseMemoryMB == 0 { // queued before an update
		d.s.BaseMemoryMB, d.s.BaseCPUMillis = d.s.MemoryMB, d.s.CPUMillis
	}
	d.s.MemoryMB, d.s.CPUMillis = d.s.BaseMemoryMB, d.s.BaseCPUMillis
	if memory != nil {
		d.s.MemoryMB = max(d.s.MemoryMB, min(*memory, int64(z.MaxMemoryMB)))
	}
	if cpu != nil {
		d.s.CPUMillis = max(d.s.CPUMillis, min(*cpu, int64(z.MaxCPUMillis)))
	}
	list, err := candidates(ctx, tx, d.appID)
	if err != nil {
		return err
	}
	count, err := servers(ctx, tx, d.appID)
	if err != nil {
		return err
	}
	lo, hi := bounds(z, multi, low, high, count)
	d.s.NodeIDs = place(list, nil, min(max(live, lo), hi), d.s.MemoryMB, false)
	return nil
}

// planScale adds the steps that take an app from its present copies to the
// size in the configuration. It also replaces copies on lost servers and
// removes leftover containers.
func (e *Engine) planScale(ctx context.Context, tx pgx.Tx, d *deployment, add func(kind string, node *string, slot *int)) error {
	live, err := e.copies(ctx, tx, d.appID)
	if err != nil {
		return err
	}
	list, err := candidates(ctx, tx, d.appID)
	if err != nil {
		return err
	}
	have, used := map[string]int{}, map[int]bool{}
	for _, c := range live {
		used[c.Slot] = true
		if !c.Lost {
			have[c.NodeID]++
		}
	}
	d.s.NodeIDs = []string{}
	start := func(slot int) bool {
		chosen := place(list, have, 1, d.s.MemoryMB, true)
		if len(chosen) == 0 {
			return false
		}
		have[chosen[0]]++
		d.s.NodeIDs = append(d.s.NodeIDs, chosen[0])
		add("start", &chosen[0], &slot)
		add("promote", &chosen[0], &slot)
		return true
	}
	// Give up lost copies first, then ones that share a server.
	var drop []copyRow
	for len(live) > d.s.Copies {
		i := 0
		for j, c := range live {
			if (c.Lost && !live[i].Lost) || (c.Lost == live[i].Lost && have[c.NodeID] >= have[live[i].NodeID]) {
				i = j
			}
		}
		if !live[i].Lost {
			have[live[i].NodeID]--
		}
		drop = append(drop, live[i])
		live = slices.Delete(live, i, i+1)
	}
	count := len(live)
	for _, c := range live {
		if c.Lost {
			start(c.Slot) // promoting it retires the lost copy
		}
	}
	for slot := 0; count < d.s.Copies; slot++ {
		if used[slot] {
			continue
		}
		if !start(slot) {
			break
		}
		count++
	}
	clean := map[string]bool{}
	for _, c := range live {
		if !c.Lost && (c.MemoryMB != d.s.MemoryMB || c.CPUMillis != d.s.CPUMillis) {
			add("resize", &c.NodeID, &c.Slot)
		}
	}
	for _, c := range drop {
		add("release", &c.NodeID, &c.Slot)
		clean[c.NodeID] = !c.Lost
	}
	leftover, err := leftovers(ctx, tx, d.appID)
	if err != nil {
		return err
	}
	for _, id := range leftover {
		clean[id] = true
	}
	for _, id := range slices.Sorted(maps.Keys(clean)) {
		if clean[id] {
			add("retire", &id, nil)
		}
	}
	return nil
}

// leftovers lists the online servers that still have containers which are no
// longer live.
func leftovers(ctx context.Context, q querier, appID string) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT DISTINCT n.id::text FROM app_instances i JOIN nodes n ON n.id = i.node_id
		WHERE i.app_id = $1 AND i.state <> 'live' AND n.last_seen_at > now() - interval '45 seconds'`, appID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// attention knows since when Harbour has watched the servers without a gap.
// After a restart, a suspended machine or a database that was away, every
// server looks silent until it has called again.
type attention struct{ since, last time.Time }

func (a *attention) check(now time.Time, ok bool) {
	now = now.Round(0) // the wall clock: the other one stops while a machine sleeps
	if !ok || now.Sub(a.last) > 3*scaleInterval || now.Before(a.last) {
		a.since = now
	}
	a.last = now
}

// scale keeps every app at the size it needs, and finishes deletions, until
// ctx ends.
func (e *Engine) scale(ctx context.Context) {
	var watching attention
	for {
		wait(ctx, scaleInterval)
		if ctx.Err() != nil {
			return
		}
		rows, err := e.Pool.Query(ctx, `
			SELECT id::text FROM apps a WHERE deleting_at IS NULL AND EXISTS (SELECT 1 FROM app_instances WHERE app_id = a.id)
			  AND NOT EXISTS (SELECT 1 FROM deployments WHERE app_id = a.id AND finished_at IS NULL) ORDER BY id`)
		var ids []string
		if err == nil {
			ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		watching.check(time.Now(), err == nil)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("cannot look for apps to scale", "error", err)
			}
			continue
		}
		if err := e.resumeDeletes(ctx); err != nil && ctx.Err() == nil {
			slog.Error("cannot resume a deletion", "error", err)
		}
		for _, id := range ids {
			err := pgx.BeginFunc(ctx, e.Pool, func(tx pgx.Tx) error { return e.scaleApp(ctx, tx, id, watching.since) })
			if err != nil && ctx.Err() == nil && !errors.Is(err, pgx.ErrNoRows) {
				slog.Error("cannot scale", "app", id, "error", err)
			}
		}
	}
}

// scaleApp queues at most one change for an app.
func (e *Engine) scaleApp(ctx context.Context, tx pgx.Tx, appID string, watchingSince time.Time) error {
	var multi, idle bool
	var low, high *int
	var last *time.Time
	var failed *bool
	// ErrNoRows: a deployment holds the row, so there is nothing to do yet.
	if err := tx.QueryRow(ctx, `
		SELECT multi_server, min_copies, max_copies,
		       NOT EXISTS (SELECT 1 FROM deployments WHERE app_id = a.id AND finished_at IS NULL),
		       d.finished_at, d.kind = 'scale' AND d.status <> 'succeeded'
		FROM apps a LEFT JOIN LATERAL (
		  SELECT finished_at, kind, status FROM deployments WHERE app_id = a.id AND finished_at IS NOT NULL ORDER BY finished_at DESC LIMIT 1) d ON true
		WHERE a.id = $1 AND deleting_at IS NULL FOR UPDATE OF a SKIP LOCKED`, appID).
		Scan(&multi, &low, &high, &idle, &last, &failed); err != nil {
		return err
	}
	if !idle {
		return nil
	}
	now, settled := time.Now(), time.Time{}
	if last != nil {
		settled = *last
	}
	tried := failed != nil && *failed
	live, err := e.copies(ctx, tx, appID)
	if err != nil {
		return err
	}
	if len(live) == 0 {
		return nil // never got anywhere, or is taken down
	}

	// All copies normally run the same version; an aborted rollout mixes them.
	version, mixed := live[0], false
	for _, c := range live {
		mixed = mixed || c.VersionID != version.VersionID
		if c.Number > version.Number {
			version = c
		}
	}
	var raw []byte
	var s frozen
	if err := tx.QueryRow(ctx, `SELECT config FROM deployments WHERE id = $1`, version.VersionID).Scan(&raw); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	if s.BaseMemoryMB == 0 {
		s.BaseMemoryMB, s.BaseCPUMillis = s.MemoryMB, s.CPUMillis
	}
	current := size{len(live), math.MaxInt64, math.MaxInt64}
	have, cores, lost := map[string]int{}, int64(math.MaxInt64), []string{}
	for _, c := range live {
		current.MemoryMB, current.CPUMillis = min(current.MemoryMB, c.MemoryMB), min(current.CPUMillis, c.CPUMillis)
		if c.CPUs != nil {
			cores = min(cores, int64(*c.CPUs)*1000)
		}
		if c.Lost {
			lost = append(lost, c.NodeName)
		} else {
			have[c.NodeID]++
		}
	}
	list, err := candidates(ctx, tx, appID)
	if err != nil {
		return err
	}

	if len(lost) > 0 {
		if now.Round(0).Sub(watchingSince) < e.lostAfter() || (tried && now.Sub(settled) < moveRetry) ||
			len(place(list, have, 1, current.MemoryMB, true)) == 0 {
			return nil
		}
		slices.Sort(lost)
		return e.enqueueScale(ctx, tx, appID, version.VersionID, s, current, strings.Join(slices.Compact(lost), " and ")+" is offline: copies moved")
	}
	if tried && now.Sub(settled) < scaleRetry {
		return nil
	}

	p := e.config().Scaling
	count, err := servers(ctx, tx, appID)
	if err != nil {
		return err
	}
	lo, hi := bounds(p, multi, low, high, count)
	sit := situation{
		now:         size{current.Copies, current.MemoryMB, min(current.CPUMillis, cores)},
		base:        size{lo, s.BaseMemoryMB, min(s.BaseCPUMillis, cores)},
		max:         size{hi, max(s.BaseMemoryMB, int64(p.MaxMemoryMB)), min(max(s.BaseCPUMillis, int64(p.MaxCPUMillis)), cores)},
		roomForCopy: len(place(list, have, 1, current.MemoryMB, true)) > 0,
		roomForLimits: func(memory int64) bool {
			return !slices.ContainsFunc(list, func(c candidate) bool {
				return have[c.ID] > 0 && c.Memory > 0 && c.Reserved+int64(have[c.ID])*memory > c.Memory
			})
		},
	}
	if !mixed {
		sit.busy = e.average(live, now, settled, p.UpSeconds)
		sit.quiet = e.average(live, now, settled, p.DownSeconds)
	}
	next, reason := decide(sit, p)
	if reason != "" {
		return e.enqueueScale(ctx, tx, appID, version.VersionID, s, next, reason+": "+change(sit.now, next))
	}
	if now.Sub(settled) > cleanAfter {
		if left, err := leftovers(ctx, tx, appID); err != nil || len(left) > 0 {
			return errors.Join(err, e.enqueueScale(ctx, tx, appID, version.VersionID, s, current, "Removed leftover containers"))
		}
	}
	return nil
}

// average is the use of all copies over the last seconds. Nothing from
// before the last change counts.
func (e *Engine) average(live []copyRow, now, settled time.Time, seconds int) *load {
	since := now.Add(-time.Duration(seconds) * time.Second)
	if since.Before(settled) {
		return nil
	}
	var l load
	for _, c := range live {
		avg, peak, ok := e.usage.average(c.NodeID, c.ContainerID, since, now)
		if !ok {
			return nil
		}
		l.CPU += avg.cpu
		l.Memory, l.Peak = max(l.Memory, avg.memory), max(l.Peak, peak)
	}
	return &l
}

func change(from, to size) string {
	switch {
	case from.Copies != to.Copies:
		return fmt.Sprintf("%d → %d copies", from.Copies, to.Copies)
	case from.MemoryMB != to.MemoryMB:
		return fmt.Sprintf("%d → %d MB memory", from.MemoryMB, to.MemoryMB)
	default:
		return fmt.Sprintf("%g → %g CPU cores", float64(from.CPUMillis)/1000, float64(to.CPUMillis)/1000)
	}
}

func (e *Engine) enqueueScale(ctx context.Context, tx pgx.Tx, appID, versionID string, s frozen, to size, reason string) error {
	s.NodeIDs, s.Copies, s.MemoryMB, s.CPUMillis = []string{}, to.Copies, to.MemoryMB, to.CPUMillis
	config, err := json.Marshal(s)
	if err != nil {
		return err
	}
	slog.Info("scaling", "app", appID, "reason", reason)
	_, err = tx.Exec(ctx, `
		WITH d AS (
		  INSERT INTO deployments (app_id, kind, trigger, version_id, commit_message, image_ref, image_digest, env_enc, config)
		  SELECT app_id, 'scale', 'auto', id, $3, image_ref, image_digest, env_enc, $4 FROM deployments WHERE id = $2
		  RETURNING id)
		INSERT INTO jobs (app_id, deployment_id) SELECT $1, id FROM d`, appID, versionID, reason, config)
	return err
}

// Scale is what the dashboard shows about an app's size.
type Scale struct {
	Copies []Copy       `json:"copies"`
	Events []ScaleEvent `json:"events,omitempty"` // for administrators, newest first
}

type Copy struct {
	Copy       int      `json:"copy"`
	Server     string   `json:"server"`
	Offline    bool     `json:"offline"`
	Number     int      `json:"number"`
	MemoryMB   int64    `json:"memoryMb"`
	CPUMillis  int64    `json:"cpuMillis"`
	UsedMemory *float64 `json:"usedMemoryMb"` // nil when not known
	UsedCPU    *float64 `json:"usedCpuMillis"`
}

type ScaleEvent struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason"`
	Error     *string   `json:"error"`
	CreatedAt time.Time `json:"createdAt"`
}

func (e *Engine) Scale(ctx context.Context, appID string, admin bool) (Scale, error) {
	v := Scale{Copies: []Copy{}}
	live, err := e.copies(ctx, e.Pool, appID)
	if err != nil {
		return v, err
	}
	for _, c := range live {
		out := Copy{Copy: c.Slot + 1, Server: c.NodeName, Offline: c.Lost, Number: c.Number, MemoryMB: c.MemoryMB, CPUMillis: c.limit()}
		if s, ok := e.usage.latest(c.NodeID, c.ContainerID); ok {
			out.UsedMemory, out.UsedCPU = &s.memory, &s.cpu
		}
		v.Copies = append(v.Copies, out)
	}
	if !admin {
		return v, nil
	}
	rows, err := e.Pool.Query(ctx, `
		SELECT id, status, coalesce(commit_message, ''), error, created_at FROM deployments
		WHERE app_id = $1 AND kind = 'scale' ORDER BY created_at DESC LIMIT 20`, appID)
	if err != nil {
		return v, err
	}
	v.Events, err = pgx.AppendRows([]ScaleEvent{}, rows, pgx.RowToStructByPos[ScaleEvent])
	return v, err
}
