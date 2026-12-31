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
	if err != nil || tables != 19 { // 18 application tables and schema_migrations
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
