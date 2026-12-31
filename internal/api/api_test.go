package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/settings/settingstest"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

func TestRoutes(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":       {Data: []byte("<title>Harbour</title>")},
		"assets/app-1a.js": {Data: []byte("js")},
	}
	store := settingstest.Store(t, nil, nil, "https://harbour.example.com", nil)
	svc := auth.New(nil, nil, store, config.Control{})
	up, err := New(Deps{DB: fakeDB{}, Auth: svc, Settings: store, Dist: dist})
	if err != nil {
		t.Fatal(err)
	}
	down, _ := New(Deps{DB: fakeDB{errors.New("down")}, Auth: svc, Settings: store, Dist: dist})

	for _, tc := range []struct {
		method, path string
		down         bool
		status       int
		body, cache  string
	}{
		{"GET", "/", false, 200, "Harbour", "no-cache"},
		{"GET", "/index.html", false, 200, "Harbour", "no-cache"},
		{"GET", "/apps/123/logs", false, 200, "Harbour", "no-cache"},
		{"GET", "/assets/app-1a.js", false, 200, "js", "public, max-age=31536000, immutable"},
		{"GET", "/assets/gone.js", false, 404, "not found", ""},
		{"GET", "/api/nope", false, 404, "not found", ""},
		{"POST", "/apps", false, 404, "not found", ""},
		{"GET", "/api/status", false, 200, `"ok"`, ""},
		{"GET", "/api/status", true, 503, "unavailable", ""},
		{"GET", "/readyz", true, 503, "down", ""},
		{"GET", "/healthz", true, 200, "ok", ""},
	} {
		h := up
		if tc.down {
			h = down
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || w.Header().Get("Cache-Control") != tc.cache {
			t.Errorf("%s %s (down=%v): %d %q cache=%q", tc.method, tc.path, tc.down, w.Code, w.Body, w.Header().Get("Cache-Control"))
		}
		if w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no CSP", tc.path)
		}
	}
}
