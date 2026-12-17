package crypto_test

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/crypto/cryptotest"
)

// TestLocalConformance runs the KeyProvider suite KMS also passes.
func TestLocalConformance(t *testing.T) {
	t.Parallel()
	key := make([]byte, crypto.DEKSize)
	_, _ = rand.Read(key)
	kp, err := crypto.NewLocal(key)
	require.NoError(t, err)
	cryptotest.KeyProvider(t, kp)
}
