// Package settingstest makes settings stores for tests.
package settingstest

import (
	"net/url"
	"testing"

	"github.com/hhhug000/harbour/internal/config"
	"github.com/hhhug000/harbour/internal/crypto"
	"github.com/hhhug000/harbour/internal/settings"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store returns valid settings for a dashboard at publicURL, after change.
func Store(t *testing.T, pool *pgxpool.Pool, sealer *crypto.Sealer, publicURL string, change func(*settings.Settings)) *settings.Store {
	t.Helper()
	u, err := url.Parse(publicURL)
	if err != nil {
		t.Fatal(err)
	}
	s := settings.FromConfig(config.Control{
		PublicURL: u, AppsDomain: "apps.test", MaxUploadBytes: 10 << 20,
		Build: config.Build{MemoryMB: 1024, CPUMillis: 2000, PIDs: 1024, TimeoutMinutes: 3},
	})
	if change != nil {
		change(&s)
	}
	store, err := settings.NewStore(pool, sealer, s)
	if err != nil {
		t.Fatal(err)
	}
	return store
}
