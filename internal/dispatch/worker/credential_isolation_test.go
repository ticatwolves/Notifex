package worker_test

// Security sweep (ADR-019 slice 9): a tenant's send can never use another
// tenant's credential, even if a bug or a tampered row points it there.
// End to end through the worker; the layers themselves are tested one at a
// time elsewhere (store scoping and RLS: internal/store; associated data and
// per-tenant data keys: internal/crypto). A credential is read in the
// notification's tenant scope, and a secret only opens under its own
// tenant's data key with its tenant and row as associated data.

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/workflow"
)

// signingWorld: a webhook action and a BYO signing credential; returns the
// credential's id and its generated secret.
func signingWorld(t *testing.T) (*h, uuid.UUID, string) {
	t.Helper()
	x := newH(t)
	x.action("webhook", workflow.Content{Body: map[string]any{"order": "{{payload.id}}"}})
	c, secret, err := x.creds.Create(context.Background(), x.owner, credential.CreateInput{Channel: "webhook", Provider: "signing", Name: "hooks",
		Config: map[string]any{"url": "https://hooks.acme.test/notifex"}})
	require.NoError(t, err)
	require.NotEmpty(t, secret)
	x.activate()
	return x, c.ID, secret
}

// usedSecret reports whether any send of x's mock carried secret.
func usedSecret(x *h, secret string) bool {
	for _, s := range x.mock.Sent() {
		for _, v := range s.Credential.Secret {
			if v == secret {
				return true
			}
		}
	}
	return false
}

func TestCredentialIsolation(t *testing.T) {
	t.Parallel()

	t.Run("each tenant sends with its own credential", func(t *testing.T) {
		t.Parallel()
		a, aCred, aSecret := signingWorld(t)
		b, bCred, bSecret := signingWorld(t)
		aOut := a.only(a.trigger(1), "webhook")
		bOut := b.only(b.trigger(1), "webhook")
		a.drain(a.w, "webhook")
		b.drain(b.w, "webhook")
		require.Equal(t, store.NotifDelivered, a.get(aOut.ID).Status)
		require.Equal(t, store.NotifDelivered, b.get(bOut.ID).Status)
		require.Len(t, a.mock.Sent(), 1)
		assert.Equal(t, aCred, *a.mock.Sent()[0].Credential.ID)
		assert.True(t, usedSecret(a, aSecret))
		assert.False(t, usedSecret(a, bSecret))
		assert.Equal(t, bCred, *b.mock.Sent()[0].Credential.ID)
		assert.False(t, usedSecret(b, aSecret))
	})

	t.Run("a notification pointed at another tenant's credential fails closed", func(t *testing.T) {
		t.Parallel()
		a, _, _ := signingWorld(t)
		_, bCred, bSecret := signingWorld(t)
		o := a.only(a.trigger(1), "webhook")
		// The bug or tampering: a's notification names b's credential.
		_, err := a.db.Exec(`UPDATE notifications SET credential_id = $1 WHERE id = $2`, bCred, o.ID)
		require.NoError(t, err)

		a.drain(a.w, "webhook")
		n := a.get(o.ID)
		assert.Equal(t, store.NotifFailed, n.Status)
		assert.Equal(t, "credential_unavailable", n.LastErrorCode, "not found in a's scope: as if deleted")
		assert.Empty(t, a.mock.Sent(), "nothing reached the vendor")
		assert.False(t, usedSecret(a, bSecret))
	})

	t.Run("another tenant's sealed secret copied onto a credential does not open", func(t *testing.T) {
		t.Parallel()
		a, aCred, aSecret := signingWorld(t)
		_, bCred, bSecret := signingWorld(t)
		o := a.only(a.trigger(1), "webhook")
		// The tampering: b's ciphertext replaces a's, row ids unchanged.
		_, err := a.db.Exec(`UPDATE channel_credentials SET secret_ciphertext = (SELECT secret_ciphertext FROM channel_credentials WHERE id = $1) WHERE id = $2`, bCred, aCred)
		require.NoError(t, err)

		a.w.Handle(context.Background(), a.q.ReceiveOne("webhook"))
		assert.Empty(t, a.mock.Sent(), "a secret that won't decrypt is never sent")
		assert.False(t, usedSecret(a, bSecret))
		assert.False(t, usedSecret(a, aSecret))
		assert.NotEqual(t, store.NotifDelivered, a.get(o.ID).Status)
		_, err = a.creds.Secret(context.Background(), a.prod.TenantID, aCred)
		require.Error(t, err, "the associated data binds a secret to its tenant and row")
	})
}
