package rollout

import (
	"cmp"
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
)

// candidate is a server a copy of an app may go to.
type candidate struct {
	ID       string
	Position int
	Online   bool
	Memory   int64 // MB; 0 when the agent has not reported it
	Reserved int64 // MB promised to copies of other apps
	Load     int   // copies of other apps, running or on their way
	Own      int   // running copies of this app
}

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// candidates lists the servers an administrator pinned the app to, or else
// those that take apps and are online.
func candidates(ctx context.Context, q querier, appID string) ([]candidate, error) {
	rows, err := q.Query(ctx, `
		WITH pinned AS (SELECT node_id, position FROM app_nodes WHERE app_id = $1),
		eligible AS (
		  SELECT node_id AS id, position FROM pinned
		  UNION ALL
		  SELECT id, position FROM nodes WHERE NOT EXISTS (SELECT 1 FROM pinned) AND accepts_apps)
		SELECT n.id::text, e.position, online, coalesce(n.memory_mb, 0),
		       (SELECT coalesce(sum(memory_mb), 0) FROM app_instances WHERE node_id = n.id AND state = 'live' AND app_id <> $1),
		       (SELECT count(*) FROM app_instances WHERE node_id = n.id AND state = 'live' AND app_id <> $1) +
		       (SELECT count(*) FROM deployments WHERE finished_at IS NULL AND app_id <> $1 AND config->'nodeIds' ? n.id::text),
		       (SELECT count(*) FROM app_instances WHERE node_id = n.id AND state = 'live' AND app_id = $1)
		FROM eligible e JOIN nodes n ON n.id = e.id,
		  LATERAL (SELECT coalesce(n.last_seen_at > now() - interval '45 seconds', false) AS online) o
		WHERE n.disabled_at IS NULL AND (online OR EXISTS (SELECT 1 FROM pinned))`, appID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
}

// place picks servers for n more copies. have counts the copies that are
// already there. With strict, it stops at servers that are offline or have too
// little memory; otherwise those are only the last choice.
func place(list []candidate, have map[string]int, n int, memory int64, strict bool) []string {
	count := map[string]int{}
	for id, c := range have {
		count[id] = c
	}
	fits := func(c candidate) bool {
		return c.Memory == 0 || c.Reserved+int64(count[c.ID]+1)*memory <= c.Memory
	}
	yes := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	out := []string{}
	for range n {
		options := list
		if strict {
			options = slices.DeleteFunc(slices.Clone(list), func(c candidate) bool { return !c.Online || !fits(c) })
		}
		if len(options) == 0 {
			break
		}
		best := slices.MinFunc(options, func(a, b candidate) int {
			return cmp.Or(
				cmp.Compare(yes(b.Online), yes(a.Online)),
				cmp.Compare(yes(fits(b)), yes(fits(a))),
				cmp.Compare(count[a.ID], count[b.ID]),
				cmp.Compare(yes(b.Own > 0), yes(a.Own > 0)), // stay where it runs
				cmp.Compare(a.Load, b.Load),
				cmp.Compare(a.Position, b.Position),
				cmp.Compare(a.ID, b.ID),
			)
		})
		count[best.ID]++
		out = append(out, best.ID)
	}
	return out
}
