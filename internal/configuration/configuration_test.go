package configuration_test

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/configuration"
)

func clearEnv(t *testing.T) {
	t.Helper()

	for _, key := range []string{
		"API_ADDRESS",
		"INTERNAL_ADDRESS",
		"DB_APP_URL",
		"DB_OWNER_URL",
		"SEED_FILE",
		"SEED_ALLOW_OLDER",
		"OIDC_ISSUER_URL",
		"OIDC_CLIENT_ID",
		"OIDC_CLIENT_SECRET",
		"OIDC_REDIRECT_URL",
		"OIDC_ALLOWED_SUBS",
		"COOKIE_SECURE",
		"SESSION_SLIDING_TTL",
		"SESSION_MAX_TTL",
		"AUTH_RATE_LIMIT",
	} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
}

func TestParse_Serve(t *testing.T) {
	defaults := configuration.Config{
		APIAddress:        ":8080",
		InternalAddress:   ":9090",
		CookieSecure:      true,
		SessionSlidingTTL: 720 * time.Hour,
		SessionMaxTTL:     2160 * time.Hour,
		AuthRateLimit:     20,
	}

	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		expected configuration.Config
	}{
		{name: "defaults", args: []string{"serve"}, expected: defaults},
		{
			name: "environment",
			args: []string{"serve"},
			env: map[string]string{
				"API_ADDRESS":         ":1",
				"INTERNAL_ADDRESS":    ":2",
				"DB_APP_URL":          "postgres://flight_briefing_app@127.0.0.1:5432/flight_briefing?sslmode=disable",
				"OIDC_ISSUER_URL":     "http://127.0.0.1:5556/dex",
				"OIDC_CLIENT_ID":      "flight-briefing-local",
				"OIDC_CLIENT_SECRET":  "test-oidc-client-secret",
				"OIDC_REDIRECT_URL":   "http://127.0.0.1:8080/api/auth/callback",
				"OIDC_ALLOWED_SUBS":   "sub-1, sub-2",
				"COOKIE_SECURE":       "false",
				"SESSION_SLIDING_TTL": "24h",
				"SESSION_MAX_TTL":     "168h",
				"AUTH_RATE_LIMIT":     "10",
			},
			expected: configuration.Config{
				APIAddress:        ":1",
				InternalAddress:   ":2",
				DatabaseAppURL:    "postgres://flight_briefing_app@127.0.0.1:5432/flight_briefing?sslmode=disable",
				OIDCIssuerURL:     "http://127.0.0.1:5556/dex",
				OIDCClientID:      "flight-briefing-local",
				OIDCClientSecret:  "test-oidc-client-secret",
				OIDCRedirectURL:   "http://127.0.0.1:8080/api/auth/callback",
				OIDCAllowedSubs:   []string{"sub-1", "sub-2"},
				CookieSecure:      false,
				SessionSlidingTTL: 24 * time.Hour,
				SessionMaxTTL:     168 * time.Hour,
				AuthRateLimit:     10,
			},
		},
		{
			name: "empty environment variables fall back to defaults",
			args: []string{"serve"},
			env: map[string]string{
				"API_ADDRESS":         "",
				"INTERNAL_ADDRESS":    "",
				"COOKIE_SECURE":       "",
				"SESSION_SLIDING_TTL": "",
				"SESSION_MAX_TTL":     "",
				"AUTH_RATE_LIMIT":     "",
				"OIDC_ALLOWED_SUBS":   "",
			},
			expected: defaults,
		},
		{
			name: "whitespace environment variables fall back to defaults",
			args: []string{"serve"},
			env: map[string]string{
				"API_ADDRESS":         "   ",
				"INTERNAL_ADDRESS":    "\t ",
				"COOKIE_SECURE":       "   ",
				"SESSION_SLIDING_TTL": "   ",
				"SESSION_MAX_TTL":     "   ",
				"AUTH_RATE_LIMIT":     "   ",
				"OIDC_ALLOWED_SUBS":   "   ",
			},
			expected: defaults,
		},
		{
			name: "flags take precedence over empty environment variables",
			args: []string{"serve", "--no-cookie-secure", "--auth-rate-limit=5"},
			env: map[string]string{
				"COOKIE_SECURE":   "",
				"AUTH_RATE_LIMIT": "   ",
			},
			expected: configuration.Config{
				APIAddress:        ":8080",
				InternalAddress:   ":9090",
				CookieSecure:      false,
				SessionSlidingTTL: 720 * time.Hour,
				SessionMaxTTL:     2160 * time.Hour,
				AuthRateLimit:     5,
			},
		},
		{
			name: "flags take precedence",
			args: []string{"serve", "--api-address", ":3", "--internal-address=:4", "--no-cookie-secure"},
			env: map[string]string{
				"API_ADDRESS":      ":1",
				"INTERNAL_ADDRESS": ":2",
				"COOKIE_SECURE":    "true",
			},
			expected: configuration.Config{
				APIAddress:        ":3",
				InternalAddress:   ":4",
				CookieSecure:      false,
				SessionSlidingTTL: 720 * time.Hour,
				SessionMaxTTL:     2160 * time.Hour,
				AuthRateLimit:     20,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			got, err := configuration.Parse(tc.args)

			require.NoError(t, err)
			assert.Equal(t, configuration.CommandServe, got.Command)
			assert.Equal(t, tc.expected, got.Serve)
		})
	}
}

func TestParse_Migrate(t *testing.T) {
	clearEnv(t)
	ownerURL := "postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing?sslmode=disable"
	t.Setenv("DB_OWNER_URL", ownerURL)

	got, err := configuration.Parse([]string{"migrate"})

	require.NoError(t, err)
	assert.Equal(t, configuration.CommandMigrate, got.Command)
	assert.Equal(t, ownerURL, got.Migrate.DatabaseOwnerURL)
}

func TestParse_Seed(t *testing.T) {
	ownerURL := "postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing?sslmode=disable"
	overrideURL := "postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing_test?sslmode=disable"

	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		expected configuration.SeedConfig
	}{
		{
			name: "flag file with env owner url",
			args: []string{"seed", "--file", "deploy/dev/seed-fixture.yaml"},
			env: map[string]string{
				"DB_OWNER_URL": ownerURL,
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: ownerURL,
				File:             "deploy/dev/seed-fixture.yaml",
			},
		},
		{
			name: "environment variables",
			args: []string{"seed"},
			env: map[string]string{
				"DB_OWNER_URL": ownerURL,
				"SEED_FILE":    "/etc/flight-briefing/seed.yaml",
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: ownerURL,
				File:             "/etc/flight-briefing/seed.yaml",
			},
		},
		{
			name: "flags take precedence over environment",
			args: []string{"seed", "--database-owner-url", overrideURL, "--file", "custom-seed.yaml"},
			env: map[string]string{
				"DB_OWNER_URL": ownerURL,
				"SEED_FILE":    "/etc/flight-briefing/seed.yaml",
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: overrideURL,
				File:             "custom-seed.yaml",
			},
		},
		{
			name: "empty environment variables fall back to empty",
			args: []string{"seed"},
			env: map[string]string{
				"DB_OWNER_URL": "",
				"SEED_FILE":    "",
			},
			expected: configuration.SeedConfig{},
		},
		{
			name: "whitespace environment variables fall back to empty",
			args: []string{"seed"},
			env: map[string]string{
				"DB_OWNER_URL": "   ",
				"SEED_FILE":    "\t ",
			},
			expected: configuration.SeedConfig{},
		},
		{
			name: "flags take precedence over empty or whitespace environment",
			args: []string{"seed", "--database-owner-url", overrideURL, "--file", "custom-seed.yaml"},
			env: map[string]string{
				"DB_OWNER_URL": "   ",
				"SEED_FILE":    "",
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: overrideURL,
				File:             "custom-seed.yaml",
			},
		},
		{
			name: "allow older flag",
			args: []string{"seed", "--file", "deploy/dev/seed-fixture.yaml", "--allow-older"},
			env: map[string]string{
				"DB_OWNER_URL": ownerURL,
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: ownerURL,
				File:             "deploy/dev/seed-fixture.yaml",
				AllowOlder:       true,
			},
		},
		{
			name: "allow older environment variable",
			args: []string{"seed"},
			env: map[string]string{
				"DB_OWNER_URL":     ownerURL,
				"SEED_FILE":        "deploy/dev/seed-fixture.yaml",
				"SEED_ALLOW_OLDER": "true",
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: ownerURL,
				File:             "deploy/dev/seed-fixture.yaml",
				AllowOlder:       true,
			},
		},
		{
			name: "empty and whitespace allow older environment fall back to false",
			args: []string{"seed"},
			env: map[string]string{
				"DB_OWNER_URL":     ownerURL,
				"SEED_FILE":        "deploy/dev/seed-fixture.yaml",
				"SEED_ALLOW_OLDER": "",
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: ownerURL,
				File:             "deploy/dev/seed-fixture.yaml",
				AllowOlder:       false,
			},
		},
		{
			name: "whitespace allow older environment falls back to false",
			args: []string{"seed"},
			env: map[string]string{
				"DB_OWNER_URL":     ownerURL,
				"SEED_FILE":        "deploy/dev/seed-fixture.yaml",
				"SEED_ALLOW_OLDER": "   ",
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: ownerURL,
				File:             "deploy/dev/seed-fixture.yaml",
				AllowOlder:       false,
			},
		},
		{
			name: "allow older flag takes precedence over empty environment",
			args: []string{"seed", "--allow-older"},
			env: map[string]string{
				"DB_OWNER_URL":     ownerURL,
				"SEED_FILE":        "deploy/dev/seed-fixture.yaml",
				"SEED_ALLOW_OLDER": "",
			},
			expected: configuration.SeedConfig{
				DatabaseOwnerURL: ownerURL,
				File:             "deploy/dev/seed-fixture.yaml",
				AllowOlder:       true,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			got, err := configuration.Parse(tc.args)

			require.NoError(t, err)
			assert.Equal(t, configuration.CommandSeed, got.Command)
			assert.Equal(t, tc.expected, got.Seed)
		})
	}
}

func TestParse_InvalidEnvRejected(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "invalid auth rate limit", env: map[string]string{"AUTH_RATE_LIMIT": "abc"}},
		{name: "invalid cookie secure", env: map[string]string{"COOKIE_SECURE": "maybe"}},
		{name: "invalid session sliding ttl", env: map[string]string{"SESSION_SLIDING_TTL": "notaduration"}},
		{name: "invalid session max ttl", env: map[string]string{"SESSION_MAX_TTL": "notaduration"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			got, err := configuration.Parse([]string{"serve"})

			require.Error(t, err)
			assert.Nil(t, got)
		})
	}

	t.Run("invalid seed allow older", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("SEED_ALLOW_OLDER", "maybe")

		got, err := configuration.Parse([]string{"seed"})

		require.Error(t, err)
		assert.Nil(t, got)
	})
}

func TestParse_Errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "no command"},
		{name: "unknown command", args: []string{"nope"}},
		{name: "unknown flag", args: []string{"serve", "--nope"}},
		{name: "argument", args: []string{"serve", "nope"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := configuration.Parse(tc.args)

			require.Error(t, err)
			assert.Nil(t, got)
		})
	}
}
