package app_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/crypto"
)

func TestNewKeyProvider(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mk := make([]byte, crypto.DEKSize)
	_, _ = rand.Read(mk)
	local := base64.StdEncoding.EncodeToString(mk)

	kp, err := app.NewKeyProvider(ctx, config.Config{Env: config.EnvLocal, LocalMasterKey: local}, log)
	require.NoError(t, err)
	assert.IsType(t, &crypto.Local{}, kp, "local runs use the local master key")

	_, err = app.NewKeyProvider(ctx, config.Config{Env: config.EnvLocal}, log)
	assert.ErrorContains(t, err, "NOTIFEX_LOCAL_MASTER_KEY")

	for _, env := range []string{config.EnvDev, config.EnvStaging, config.EnvProd} {
		_, err := app.NewKeyProvider(ctx, config.Config{Env: env, LocalMasterKey: local}, log)
		assert.ErrorContains(t, err, "NOTIFEX_KMS_KEY_ID is required", "%s never falls back to a local key", env)
	}
}
