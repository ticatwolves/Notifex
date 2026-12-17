package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/crypto/kms"
)

// KeyProvider wraps tenant DEKs for a service (see NewKeyProvider).
func KeyProvider(ctx context.Context, rt *Runtime) (crypto.KeyProvider, error) {
	return NewKeyProvider(ctx, rt.Config, rt.Logger)
}

// NewKeyProvider returns the local master key provider in local runs and the
// KMS provider everywhere else (ADR-019 §4). A deployed environment without
// NOTIFEX_KMS_KEY_ID refuses to start; it never falls back to a local key.
func NewKeyProvider(ctx context.Context, cfg config.Config, log *slog.Logger) (crypto.KeyProvider, error) {
	if !cfg.Deployed() {
		if cfg.KMSKeyID != "" {
			return newKMS(ctx, cfg, log)
		}
		kp, err := crypto.NewLocalFromBase64(cfg.LocalMasterKey)
		if err != nil {
			return nil, fmt.Errorf("NOTIFEX_LOCAL_MASTER_KEY: %w", err)
		}
		return kp, nil
	}
	if cfg.KMSKeyID == "" {
		return nil, errors.New("NOTIFEX_KMS_KEY_ID is required outside local: tenant keys are wrapped by KMS")
	}
	return newKMS(ctx, cfg, log)
}

func newKMS(ctx context.Context, cfg config.Config, log *slog.Logger) (crypto.KeyProvider, error) {
	c, err := kms.NewClient(ctx, cfg.AWSRegion, cfg.KMSEndpoint)
	if err != nil {
		return nil, err
	}
	p, err := kms.New(ctx, c, cfg.KMSKeyID, cfg.KMSPreviousKeyARNs...)
	if err != nil {
		return nil, fmt.Errorf("NOTIFEX_KMS_KEY_ID: %w", err)
	}
	log.InfoContext(ctx, "tenant keys wrapped by KMS", slog.String("kms_key_arn", p.KeyARN()))
	return p, nil
}
