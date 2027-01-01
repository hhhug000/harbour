package db

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/hhhug000/harbour/internal/dbtest"
)

func TestMigrateConcurrentAndRepeated(t *testing.T) {
	pool := dbtest.Pool(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Migrate(context.Background(), pool); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var tables int
	err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()`).Scan(&tables)
	if err != nil || tables != 20 { // 19 application tables and schema_migrations
		t.Fatalf("got %d tables, %v", tables, err)
	}
}

func TestMigrateRefusesUnsafeStates(t *testing.T) {
	pool, ctx := dbtest.Pool(t), context.Background()
	files := func(bodies ...string) fstest.MapFS {
		out := fstest.MapFS{}
		for i, b := range bodies {
			out[fmt.Sprintf("migrations/%04d_x.sql", i+1)] = &fstest.MapFile{Data: []byte(b)}
		}
		return out
	}
	one, two := "CREATE TABLE a (id int)", "CREATE TABLE b (id int)"
	if err := migrate(ctx, pool, files(one, two)); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, pool, files(one, two+" ")); err == nil || !strings.Contains(err.Error(), "edited") {
		t.Fatalf("edited migration: %v", err)
	}
	if err := migrate(ctx, pool, files(one)); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("downgrade: %v", err)
	}
	// A failing migration must leave nothing behind.
	if err := migrate(ctx, pool, files(one, two, "CREATE TABLE c (id int); SELECT nope")); err == nil {
		t.Fatal("broken migration succeeded")
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('c') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("partial migration was kept: %v, %v", exists, err)
	}
}

func TestMigrationNumbering(t *testing.T) {
	gap := fstest.MapFS{"migrations/0002_x.sql": &fstest.MapFile{}}
	if _, err := loadMigrations(gap); err == nil {
		t.Fatal("accepted a gap in migration numbers")
	}
	if _, err := loadMigrations(migrationFiles); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsMigrationKeepsBehaviour(t *testing.T) {
	pool, ctx := dbtest.Pool(t), context.Background()
	old := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_rollouts.sql"} {
		raw, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		old["migrations/"+name] = &fstest.MapFile{Data: raw}
	}
	if err := migrate(ctx, pool, old); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (display_name) VALUES ('ada');
		INSERT INTO nodes (name, token_hash) VALUES ('b', sha256('b')), ('a', sha256('a'));
		INSERT INTO apps (owner_user_id, name, subdomain, zone, source_type, strategy, memory_mb)
		  SELECT u.id, n, n, 'x', 'zip', s, m FROM users u, (VALUES ('everywhere','sequential',512), ('single','canary',64)) v(n, s, m);
		INSERT INTO app_nodes SELECT a.id, n.id, row_number() OVER (PARTITION BY a.id) FROM apps a, nodes n WHERE a.name = 'everywhere' OR n.name = 'b'`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := pool.QueryRow(ctx, `
		SELECT string_agg(concat_ws(' ', name, multi_server, coalesce(strategy, '-'), coalesce(memory_mb::text, '-'), (SELECT count(*) FROM app_nodes WHERE app_id = apps.id)), ', ' ORDER BY name)
		  || ' / ' || (SELECT string_agg(name, '' ORDER BY position) FROM nodes) FROM apps`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "everywhere t - - 0, single f canary 64 1 / ab"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestScalingMigrationKeepsRunningApps(t *testing.T) {
	pool, ctx := dbtest.Pool(t), context.Background()
	old := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_rollouts.sql", "0003_admin_settings.sql"} {
		raw, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		old["migrations/"+name] = &fstest.MapFile{Data: raw}
	}
	if err := migrate(ctx, pool, old); err != nil {
		t.Fatal(err)
	}
	// An app on three servers, halfway through a rollout.
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (display_name) VALUES ('ada');
		INSERT INTO nodes (name, token_hash) VALUES ('a', sha256('a')), ('b', sha256('b')), ('c', sha256('c'));
		INSERT INTO apps (owner_user_id, name, subdomain, zone, source_type, env_enc) SELECT id, 'x', 'x', 'x', 'zip', 'sealed' FROM users;
		INSERT INTO deployments (app_id, number, trigger, config, finished_at) SELECT id, 1, 'upload', '{"memoryMb": 512, "cpuMillis": 1000}', now() FROM apps;
		INSERT INTO deployments (app_id, number, trigger, config) SELECT id, 2, 'upload', '{"memoryMb": 256, "cpuMillis": 500}' FROM apps;
		INSERT INTO app_instances (app_id, node_id, deployment_id, state)
		  SELECT d.app_id, n.id, d.id, CASE WHEN n.name = 'a' AND d.number = 1 THEN 'retired' ELSE 'live' END
		  FROM deployments d, nodes n WHERE (n.name = 'a') OR d.number = 1;
		INSERT INTO deployment_steps (deployment_id, position, kind, node_id) SELECT d.id, 1, 'promote', n.id FROM deployments d, nodes n WHERE number = 2 AND n.name = 'b'`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var slots, sameSlot int
	var limits string
	if err := pool.QueryRow(ctx, `
		SELECT count(DISTINCT slot), (SELECT count(*) FROM deployment_steps s JOIN app_instances i USING (node_id, slot)),
		       string_agg(memory_mb::text, ',' ORDER BY memory_mb) FROM app_instances WHERE state = 'live'`).Scan(&slots, &sameSlot, &limits); err != nil {
		t.Fatal(err)
	}
	if slots != 3 || sameSlot != 1 || limits != "256,512,512" {
		t.Fatalf("%d slots, %d matching steps, limits %s", slots, sameSlot, limits)
	}
	var env int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deployments WHERE env_enc IS NOT NULL`).Scan(&env); err != nil || env != 2 {
		t.Fatalf("%d versions kept their variables, %v", env, err)
	}
}
