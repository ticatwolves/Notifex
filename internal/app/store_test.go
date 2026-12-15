package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/store/storetest"
)

// TestOpenStoreChecksRoles: a deployed service refuses to start unless its
// pools are logins that row-level security actually confines (ADR-019 §5).
func TestOpenStoreChecksRoles(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Postgres")
	}
	ctx := context.Background()
	owner := storetest.URL(t)
	appURL, systemURL := storetest.LoginURLs(t)
	// A login in both groups could SET ROLE notifex_system and see everything.
	_, err := storetest.DB(t).ExecContext(ctx, `DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'notifex_both_test') THEN
			CREATE ROLE notifex_both_test LOGIN PASSWORD 'test' IN ROLE notifex_app, notifex_system;
		END IF;
	END $$`)
	require.NoError(t, err)
	bothURL := strings.Replace(appURL, "notifex_app_test", "notifex_both_test", 1)

	open := func(env, dsn, system string) error {
		_, pools, err := app.OpenStore(ctx, config.Config{Env: env, DatabaseURL: dsn, DatabaseSystemURL: system})
		for _, p := range pools {
			_ = p.Close()
		}
		return err
	}
	for _, tc := range []struct {
		name, env, dsn, system, want string
	}{
		{"local without a system pool is the owner, no RLS", config.EnvLocal, owner, "", ""},
		{"deployed without a system pool refuses", "staging", appURL, "", "DATABASE_SYSTEM_URL is required"},
		{"app and system logins", "staging", appURL, systemURL, ""},
		{"the owner as the app login refuses", "staging", owner, systemURL, "bypasses row-level security"},
		{"the system login as the app login refuses", "staging", systemURL, systemURL, "not a member of notifex_app"},
		{"the app login as the system login refuses", "staging", appURL, appURL, "not a member of notifex_system"},
		{"an app login that is also a system member refuses", "staging", bothURL, systemURL, "must not be a member of notifex_system"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := open(tc.env, tc.dsn, tc.system)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
