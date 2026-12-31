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
	if err != nil || tables != 18 { // 17 application tables and schema_migrations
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
