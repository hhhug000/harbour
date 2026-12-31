package api

import (
	"context"
	"testing"

	"github.com/hhhug000/harbour/internal/apps"
)

func TestNameSuggestions(t *testing.T) {
	e := newEnv(t, "main:sub-boss")
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	boss := e.browser()
	boss.signIn("main", "boss")
	check := func(b *browser, name, suggestion string, refused bool) {
		t.Helper()
		var v apps.NameCheck
		b.want(200, "GET", "/api/names/"+name, "", &v)
		if v.Suggestion != suggestion || (v.Problem != "") != refused {
			t.Errorf("%s: %+v, want suggestion %q", name, v, suggestion)
		}
	}
	check(boss, "shop", "", false)
	check(boss, "Not_valid", "", true)
	exec(`INSERT INTO apps (owner_user_id, name, subdomain, zone, source_type) SELECT id, s, s, 'apps.test', 'zip' FROM users, unnest(ARRAY['shop', 'shop-2']) s`)
	check(boss, "shop", "shop-3", true)

	// Someone who may only use some names gets one of those.
	exec(`INSERT INTO users (display_name) VALUES ('Ann')`)
	exec(`INSERT INTO oauth_identities (user_id, provider, subject) SELECT id, 'main', 'sub-ann' FROM users WHERE display_name = 'Ann'`)
	ann := e.browser()
	ann.signIn("main", "ann")
	check(ann, "blog", "", true)
	exec(`INSERT INTO domain_acls (zone, label_pattern, user_id) SELECT 'apps.test', 'ann-*', id FROM users WHERE display_name = 'Ann'`)
	check(ann, "blog", "ann-blog", true)
	check(ann, "ann-blog", "", false)

	// Another organisation's names stay private.
	exec(`INSERT INTO orgs (slug, name) VALUES ('team', 'Team')`)
	var org string
	if err := e.pool.QueryRow(ctx, `SELECT id::text FROM orgs`).Scan(&org); err != nil {
		t.Fatal(err)
	}
	ann.want(403, "GET", "/api/names/blog?org="+org, "", nil)
}
