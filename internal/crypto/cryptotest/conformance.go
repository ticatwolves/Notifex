// Package cryptotest holds the conformance suite every crypto.KeyProvider
// must pass (the local provider and KMS alike, ADR-019 §4).
package cryptotest

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/crypto"
)

// KeyProvider runs the conformance suite against kp.
func KeyProvider(t *testing.T, kp crypto.KeyProvider) {
	t.Helper()
	ctx := context.Background()
	tenant := uuid.NewString()
	ec := crypto.TenantContext(tenant)

	t.Run("generate then unwrap", func(t *testing.T) {
		dk, err := kp.GenerateDataKey(ctx, ec)
		require.NoError(t, err)
		require.Len(t, dk.Plaintext, crypto.DEKSize)
		require.NotEmpty(t, dk.Wrapped)
		require.NotEmpty(t, dk.KeyID)
		assert.False(t, bytes.Contains(dk.Wrapped, dk.Plaintext), "the wrapped key must not contain the plaintext")
		got, err := kp.Unwrap(ctx, dk.Wrapped, dk.KeyID, crypto.TenantContext(tenant))
		require.NoError(t, err)
		assert.Equal(t, dk.Plaintext, got)
	})

	t.Run("keys are fresh", func(t *testing.T) {
		a, err := kp.GenerateDataKey(ctx, ec)
		require.NoError(t, err)
		b, err := kp.GenerateDataKey(ctx, ec)
		require.NoError(t, err)
		assert.NotEqual(t, a.Plaintext, b.Plaintext)
		assert.NotEqual(t, a.Wrapped, b.Wrapped)
	})

	t.Run("bound to the encryption context", func(t *testing.T) {
		dk, err := kp.GenerateDataKey(ctx, ec)
		require.NoError(t, err)
		for name, other := range map[string]crypto.EncryptionContext{
			"another tenant":  crypto.TenantContext(uuid.NewString()),
			"another purpose": {"purpose": "something-else", "tenant_id": tenant},
			"an extra key":    {"purpose": "tenant-dek", "tenant_id": tenant, "x": "y"},
			"a missing key":   {"tenant_id": tenant},
			"empty":           nil,
		} {
			_, err := kp.Unwrap(ctx, dk.Wrapped, dk.KeyID, other)
			assert.ErrorIs(t, err, crypto.ErrDecrypt, name)
		}
	})

	t.Run("tampering fails authentication", func(t *testing.T) {
		dk, err := kp.GenerateDataKey(ctx, ec)
		require.NoError(t, err)
		// The tail of every wrapped key is authenticated ciphertext. (A
		// provider may carry unauthenticated metadata up front: local-kms puts
		// the key ARN there and ignores it, because Unwrap names the key.)
		n := len(dk.Wrapped)
		for name, w := range map[string][]byte{
			"flipped last byte":      flip(dk.Wrapped, n-1),
			"flipped 16th from last": flip(dk.Wrapped, n-16),
			"flipped 32nd from last": flip(dk.Wrapped, n-32),
			"truncated":              dk.Wrapped[:n-1],
			"empty":                  {},
		} {
			_, err := kp.Unwrap(ctx, w, dk.KeyID, ec)
			assert.ErrorIs(t, err, crypto.ErrDecrypt, name)
		}
	})

	t.Run("no tampering yields a different key", func(t *testing.T) {
		dk, err := kp.GenerateDataKey(ctx, ec)
		require.NoError(t, err)
		for i := range dk.Wrapped {
			got, err := kp.Unwrap(ctx, flip(dk.Wrapped, i), dk.KeyID, ec)
			if err == nil {
				require.Equal(t, dk.Plaintext, got, "byte %d: a tampered wrapped key unwrapped to a different DEK", i)
			}
		}
	})

	t.Run("unknown key id", func(t *testing.T) {
		dk, err := kp.GenerateDataKey(ctx, ec)
		require.NoError(t, err)
		_, err = kp.Unwrap(ctx, dk.Wrapped, "not-a-key-this-provider-holds", ec)
		assert.ErrorIs(t, err, crypto.ErrUnknownKey)
	})

	t.Run("concurrent use", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				ten := uuid.NewString()
				dk, err := kp.GenerateDataKey(ctx, crypto.TenantContext(ten))
				if !assert.NoError(t, err) {
					return
				}
				got, err := kp.Unwrap(ctx, dk.Wrapped, dk.KeyID, crypto.TenantContext(ten))
				assert.NoError(t, err)
				assert.Equal(t, dk.Plaintext, got)
			})
		}
		wg.Wait()
	})

	t.Run("field encryption end to end", func(t *testing.T) {
		src := &memSource{deks: map[uuid.UUID]crypto.WrappedDEK{}}
		a, b := uuid.New(), uuid.New()
		for _, id := range []uuid.UUID{a, b} {
			dk, err := kp.GenerateDataKey(ctx, crypto.TenantContext(id.String()))
			require.NoError(t, err)
			src.put(id, crypto.WrappedDEK{Wrapped: dk.Wrapped, KeyID: dk.KeyID, Version: 1})
			dk.Zero()
		}
		c := crypto.NewCipher(kp, src, crypto.CipherOptions{})
		row := uuid.New()
		aad := crypto.AAD{TenantID: a, RowID: row, Column: "payload"}
		ct, err := c.Encrypt(ctx, aad, []byte(`{"order":"42"}`))
		require.NoError(t, err)
		pt, err := c.Decrypt(ctx, aad, ct)
		require.NoError(t, err)
		assert.JSONEq(t, `{"order":"42"}`, string(pt))

		_, err = c.Decrypt(ctx, crypto.AAD{TenantID: b, RowID: row, Column: "payload"}, ct)
		assert.ErrorIs(t, err, crypto.ErrDecrypt, "another tenant's key")

		// A wrapped DEK copied to another tenant must not unwrap there.
		src.put(b, src.get(a))
		fresh := crypto.NewCipher(kp, src, crypto.CipherOptions{})
		_, err = fresh.Encrypt(ctx, crypto.AAD{TenantID: b, RowID: row, Column: "payload"}, []byte("x"))
		assert.ErrorIs(t, err, crypto.ErrDecrypt, "a DEK moved between tenants")
	})
}

func flip(b []byte, i int) []byte {
	out := bytes.Clone(b)
	out[i] ^= 0x01
	return out
}

type memSource struct {
	mu   sync.Mutex
	deks map[uuid.UUID]crypto.WrappedDEK
}

func (m *memSource) put(id uuid.UUID, w crypto.WrappedDEK) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deks[id] = w
}

func (m *memSource) get(id uuid.UUID) crypto.WrappedDEK {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deks[id]
}

func (m *memSource) WrappedDEK(_ context.Context, id uuid.UUID) (crypto.WrappedDEK, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.deks[id]
	if !ok {
		return crypto.WrappedDEK{}, crypto.ErrDataKeyDestroyed
	}
	return w, nil
}
