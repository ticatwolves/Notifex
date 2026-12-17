package config

import (
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load("api", "test")
	require.NoError(t, err)
	assert.Equal(t, "api", cfg.Service)
	assert.Equal(t, EnvLocal, cfg.Env)
	assert.Equal(t, slog.LevelInfo, cfg.LogLevel)
	assert.Equal(t, ":8080", cfg.HTTPAddr)
	assert.Equal(t, ":9100", cfg.OpsAddr)
	assert.Equal(t, 20*time.Second, cfg.ShutdownTimeout)
	assert.False(t, cfg.Deployed())
	assert.Equal(t, LocalDevAPIKeyPepper, cfg.APIKeyPepper, "local falls back to the public dev pepper")
	assert.Equal(t, LocalDevLocalMasterKey, cfg.LocalMasterKey)
}

func TestNoDevSecretFallbackOutsideLocal(t *testing.T) {
	t.Setenv("NOTIFEX_ENV", "staging")
	cfg, err := Load("api", "test")
	require.NoError(t, err)
	assert.Empty(t, cfg.APIKeyPepper, "deployed envs never get the dev pepper; api startup then fails on the empty value")
	assert.Empty(t, cfg.LocalMasterKey)
}

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("NOTIFEX_ENV", "staging")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("SHUTDOWN_TIMEOUT", "5s")
	t.Setenv("EGRESS_PROXY_ADDR", "egress.notifex.internal:3128")
	cfg, err := Load("dispatcher", "v1")
	require.NoError(t, err)
	assert.Equal(t, EnvStaging, cfg.Env)
	assert.Equal(t, slog.LevelDebug, cfg.LogLevel)
	assert.Equal(t, 5*time.Second, cfg.ShutdownTimeout)
	assert.True(t, cfg.Deployed())
}

func TestValidate(t *testing.T) {
	valid := Config{Env: EnvLocal, LogFormat: "json", ShutdownTimeout: time.Second, TraceSampleRatio: 1, PasswordHashConcurrency: 4, DispatchConcurrency: 10, DispatchDrainTimeout: 30 * time.Second,
		TriggerRatePerMinute: 6000, PlatformSMSDailyCap: 10000, EgressMaxConns: 1024, EgressIdleTimeout: time.Minute}
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{name: "valid", mutate: func(*Config) {}},
		{name: "unknown env", mutate: func(c *Config) { c.Env = "production" }, wantErr: "NOTIFEX_ENV"},
		{name: "bad log format", mutate: func(c *Config) { c.LogFormat = "xml" }, wantErr: "LOG_FORMAT"},
		{name: "zero shutdown", mutate: func(c *Config) { c.ShutdownTimeout = 0 }, wantErr: "SHUTDOWN_TIMEOUT"},
		{name: "sample ratio > 1", mutate: func(c *Config) { c.TraceSampleRatio = 1.5 }, wantErr: "SAMPLER_RATIO"},
		{name: "sqs endpoint in prod", mutate: func(c *Config) { c.Env = EnvProd; c.SQSEndpoint = "http://x" }, wantErr: "SQS_ENDPOINT"},
		{name: "kms endpoint in staging", mutate: func(c *Config) { c.Env = EnvStaging; c.KMSEndpoint = "http://x" }, wantErr: "KMS_ENDPOINT"},
		{name: "local pepper in staging", mutate: func(c *Config) { c.Env = EnvStaging; c.APIKeyPepper = LocalDevAPIKeyPepper }, wantErr: "API_KEY_PEPPER"},
		{name: "local pepper locally ok", mutate: func(c *Config) { c.APIKeyPepper = LocalDevAPIKeyPepper }},
		{name: "local master key in prod", mutate: func(c *Config) { c.Env = EnvProd; c.LocalMasterKey = LocalDevLocalMasterKey }, wantErr: "NOTIFEX_LOCAL_MASTER_KEY"},
		{name: "hash concurrency 0", mutate: func(c *Config) { c.PasswordHashConcurrency = 0 }, wantErr: "PASSWORD_HASH_CONCURRENCY"},
		{name: "mock vendors deployed", mutate: func(c *Config) { c.Env = EnvProd; c.DispatchVendors = "mock" }, wantErr: "DISPATCH_VENDORS"},
		{name: "mock vendors local ok", mutate: func(c *Config) { c.DispatchVendors = "mock" }},
		{name: "unknown vendors", mutate: func(c *Config) { c.DispatchVendors = "fake" }, wantErr: "DISPATCH_VENDORS"},
		{name: "bad platform from", mutate: func(c *Config) { c.PlatformEmailFrom = "Notifex <n@x.test>" }, wantErr: "PLATFORM_EMAIL_FROM"},
		{name: "deployed dispatcher needs platform from", mutate: func(c *Config) { c.Env = EnvProd; c.Service = "dispatcher"; c.DispatchEnabled = true }, wantErr: "PLATFORM_EMAIL_FROM"},
		{name: "callbacks need a public url", mutate: func(c *Config) { c.CallbacksEnabled = true }, wantErr: "PUBLIC_API_URL"},
		{name: "public url with a path", mutate: func(c *Config) { c.CallbacksEnabled = true; c.PublicAPIURL = "https://api.x.test/v1" }, wantErr: "PUBLIC_API_URL"},
		{name: "public url http when deployed", mutate: func(c *Config) {
			c.Env = EnvProd
			c.CallbacksEnabled = true
			c.PublicAPIURL = "http://api.x.test"
		}, wantErr: "https"},
		{name: "callbacks locally ok", mutate: func(c *Config) { c.CallbacksEnabled = true; c.PublicAPIURL = "http://localhost:8080" }},
		{name: "dispatch concurrency 0", mutate: func(c *Config) { c.DispatchConcurrency = 0 }, wantErr: "DISPATCH_CONCURRENCY"},
		{name: "drain below 1s", mutate: func(c *Config) { c.DispatchDrainTimeout = 500 * time.Millisecond }, wantErr: "DISPATCH_DRAIN_TIMEOUT"},
		{name: "drain above Fargate's stop window", mutate: func(c *Config) { c.DispatchDrainTimeout = 101 * time.Second }, wantErr: "DISPATCH_DRAIN_TIMEOUT"},
		{name: "trigger rate 0", mutate: func(c *Config) { c.TriggerRatePerMinute = 0 }, wantErr: "TRIGGER_RATE_PER_MINUTE"},
		{name: "negative sms cap", mutate: func(c *Config) { c.PlatformSMSDailyCap = -1 }, wantErr: "PLATFORM_SMS_DAILY_CAP"},
		{name: "dev recipient key deployed", mutate: func(c *Config) { c.Env = EnvProd; c.RecipientHashKey = LocalDevRecipientHashKey }, wantErr: "RECIPIENT_HASH_KEY"},
		{name: "bad trusted proxy", mutate: func(c *Config) { c.TrustedProxies = []string{"10.0.0.0"} }, wantErr: "TRUSTED_PROXIES"},
		{name: "trusted proxy cidr ok", mutate: func(c *Config) { c.TrustedProxies = []string{"10.0.0.0/16"} }},
		{name: "oauth id without secret", mutate: func(c *Config) { c.GoogleClientID = "id"; c.OAuthRedirectURIs = []string{"https://x/cb"} }, wantErr: "OAUTH_GOOGLE"},
		{name: "oauth without redirects", mutate: func(c *Config) { c.GitHubClientID = "id"; c.GitHubClientSecret = "s" }, wantErr: "OAUTH_REDIRECT_URIS"},
		{name: "oauth configured ok", mutate: func(c *Config) {
			c.MicrosoftClientID, c.MicrosoftClientSecret, c.OAuthRedirectURIs = "id", "s", []string{"https://console.example/cb"}
		}},
		{name: "deployed live dispatcher needs the egress proxy", mutate: func(c *Config) {
			c.Env, c.Service, c.DispatchVendors = EnvProd, "dispatcher", "live"
		}, wantErr: "EGRESS_PROXY_ADDR is required"},
		{name: "deployed dispatcher with the egress proxy ok", mutate: func(c *Config) {
			c.Env, c.Service, c.DispatchVendors, c.EgressProxyAddr = EnvProd, "dispatcher", "live", "egress.notifex.internal:3128"
		}},
		{name: "local dispatcher without proxy ok", mutate: func(c *Config) { c.Service, c.DispatchVendors = "dispatcher", "live" }},
		{name: "egress proxy without port", mutate: func(c *Config) { c.EgressProxyAddr = "egress.internal" }, wantErr: "EGRESS_PROXY_ADDR must be host:port"},
		{name: "egress max conns 0", mutate: func(c *Config) { c.EgressMaxConns = 0 }, wantErr: "EGRESS_MAX_CONNS"},
		{name: "egress idle too short", mutate: func(c *Config) { c.EgressIdleTimeout = time.Millisecond }, wantErr: "EGRESS_IDLE_TIMEOUT"},
		{name: "sqs endpoint local ok", mutate: func(c *Config) { c.SQSEndpoint = "http://elasticmq:9324" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := valid
			tt.mutate(&c)
			err := c.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// TestDatabasePasswordsMerge: a secret carries only the password; the URL is
// plain task config (ADR-019 slice 5).
func TestDatabasePasswordsMerge(t *testing.T) {
	const pass = "p@ss/w:rd" // characters that need escaping in a URL
	for _, tc := range []struct {
		name, url, pass, want, wantErr string
	}{
		{"no password leaves the URL alone", "postgres://u@h/db", "", "postgres://u@h/db", ""},
		{"password goes into the URL, escaped", "postgres://u@h/db?sslmode=require", pass, "postgres://u:p%40ss%2Fw%3Ard@h/db?sslmode=require", ""},
		{"a URL that already has one is refused", "postgres://u:x@h/db", pass, "", "already has a password"},
		{"a URL without a user is refused", "postgres://h/db", pass, "", "a user is required"},
		{"a password without a URL is refused", "", pass, "", "is required when its password is set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", tc.url)
			t.Setenv("DATABASE_PASSWORD", tc.pass)
			t.Setenv("DATABASE_SYSTEM_URL", tc.url)
			t.Setenv("DATABASE_SYSTEM_PASSWORD", tc.pass)
			cfg, err := Load("api", "test")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.NotContains(t, err.Error(), "ss/w", "the error never quotes the password")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.DatabaseURL)
			assert.Equal(t, tc.want, cfg.DatabaseSystemURL)
			assert.Empty(t, cfg.DatabasePassword, "the separate copy is dropped")
		})
	}
}
