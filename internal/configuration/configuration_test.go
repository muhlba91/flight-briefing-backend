package configuration_test

import (
	"fmt"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/configuration"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

func clearEnv(t *testing.T) {
	t.Helper()

	for _, key := range []string{
		"LOG_LEVEL",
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
		"AWC_BASE_URL",
		"AWC_TIMEOUT",
		"AWC_METAR_CACHE_MARGIN",
		"AWC_METAR_CACHE_MAX",
		"AWC_METAR_DEFAULT_INTERVAL",
		"AWC_TAF_CACHE_TTL",
		"AWC_CACHE_RECHECK",
		"AWC_MAX_CONCURRENCY",
		"AWC_REQUESTS_PER_MINUTE",
		"AWC_REQUEST_BURST",
		"BRIEFING_MAX_STATIONS",
		"JOB_WORKERS",
		"JOB_POLL_INTERVAL",
		"JOB_LEASE_TTL",
		"JOB_RENEW_INTERVAL",
		"JOB_SWEEP_INTERVAL",
		"JOB_MAX_ATTEMPTS",
		"JOB_MAX_AGE",
		"JOB_RETENTION",
		"JOB_REFRESH_COOLDOWN",
		"DEPARTURE_REFRESH_WINDOW",
		"JOB_MAX_QUEUED_PER_USER",
		"JOB_MAX_QUEUED",
		"OPERATOR_TEXT",
	} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
}

func TestParse_Serve(t *testing.T) {
	defaults := configuration.Config{
		APIAddress:              ":8080",
		InternalAddress:         ":9090",
		CookieSecure:            true,
		SessionSlidingTTL:       720 * time.Hour,
		SessionMaxTTL:           2160 * time.Hour,
		AuthRateLimit:           20,
		AWCBaseURL:              "https://aviationweather.gov",
		AWCTimeout:              10 * time.Second,
		AWCMetarCacheMargin:     time.Minute,
		AWCMetarCacheMax:        20 * time.Minute,
		AWCMetarDefaultInterval: 30 * time.Minute,
		AWCTafCacheTTL:          40 * time.Minute,
		AWCCacheRecheck:         time.Minute,
		AWCMaxConcurrency:       8,
		AWCRequestsPerMinute:    60,
		AWCRequestBurst:         40,
		BriefingMaxStations:     20,
		JobWorkers:              2,
		JobPollInterval:         time.Second,
		JobLeaseTTL:             90 * time.Second,
		JobRenewInterval:        20 * time.Second,
		JobSweepInterval:        15 * time.Second,
		JobMaxAttempts:          3,
		JobMaxAge:               6 * time.Minute,
		JobRetention:            168 * time.Hour,
		JobRefreshCooldown:      15 * time.Second,
		DepartureRefreshWindow:  2 * time.Hour,
		JobMaxQueuedPerUser:     5,
		JobMaxQueued:            50,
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
				"API_ADDRESS":                ":1",
				"INTERNAL_ADDRESS":           ":2",
				"DB_APP_URL":                 "postgres://flight_briefing_app@127.0.0.1:5432/flight_briefing?sslmode=disable",
				"OIDC_ISSUER_URL":            "http://127.0.0.1:5556/dex",
				"OIDC_CLIENT_ID":             "flight-briefing-local",
				"OIDC_CLIENT_SECRET":         "test-oidc-client-secret",
				"OIDC_REDIRECT_URL":          "http://127.0.0.1:8080/api/auth/callback",
				"OIDC_ALLOWED_SUBS":          "sub-1, sub-2",
				"COOKIE_SECURE":              "false",
				"SESSION_SLIDING_TTL":        "24h",
				"SESSION_MAX_TTL":            "168h",
				"AUTH_RATE_LIMIT":            "10",
				"AWC_BASE_URL":               "https://awc.example.test",
				"AWC_TIMEOUT":                "5s",
				"AWC_METAR_CACHE_MARGIN":     "0s",
				"AWC_METAR_CACHE_MAX":        "15m",
				"AWC_METAR_DEFAULT_INTERVAL": "1h",
				"AWC_TAF_CACHE_TTL":          "30m",
				"AWC_CACHE_RECHECK":          "2m",
				"AWC_MAX_CONCURRENCY":        "4",
				"AWC_REQUESTS_PER_MINUTE":    "21",
				"AWC_REQUEST_BURST":          "7",
				"BRIEFING_MAX_STATIONS":      "12",
				"JOB_WORKERS":                "3",
				"JOB_POLL_INTERVAL":          "2s",
				"JOB_LEASE_TTL":              "1m",
				"JOB_RENEW_INTERVAL":         "10s",
				"JOB_SWEEP_INTERVAL":         "5s",
				"JOB_MAX_ATTEMPTS":           "4",
				"JOB_MAX_AGE":                "10m",
				"JOB_RETENTION":              "24h",
				"JOB_REFRESH_COOLDOWN":       "1m",
				"DEPARTURE_REFRESH_WINDOW":   "90m",
				"JOB_MAX_QUEUED_PER_USER":    "2",
				"JOB_MAX_QUEUED":             "20",
			},
			expected: configuration.Config{
				APIAddress:              ":1",
				InternalAddress:         ":2",
				DatabaseAppURL:          "postgres://flight_briefing_app@127.0.0.1:5432/flight_briefing?sslmode=disable",
				OIDCIssuerURL:           "http://127.0.0.1:5556/dex",
				OIDCClientID:            "flight-briefing-local",
				OIDCClientSecret:        "test-oidc-client-secret",
				OIDCRedirectURL:         "http://127.0.0.1:8080/api/auth/callback",
				OIDCAllowedSubs:         []string{"sub-1", "sub-2"},
				CookieSecure:            false,
				SessionSlidingTTL:       24 * time.Hour,
				SessionMaxTTL:           168 * time.Hour,
				AuthRateLimit:           10,
				AWCBaseURL:              "https://awc.example.test",
				AWCTimeout:              5 * time.Second,
				AWCMetarCacheMargin:     0,
				AWCMetarCacheMax:        15 * time.Minute,
				AWCMetarDefaultInterval: time.Hour,
				AWCTafCacheTTL:          30 * time.Minute,
				AWCCacheRecheck:         2 * time.Minute,
				AWCMaxConcurrency:       4,
				AWCRequestsPerMinute:    21,
				AWCRequestBurst:         7,
				BriefingMaxStations:     12,
				JobWorkers:              3,
				JobPollInterval:         2 * time.Second,
				JobLeaseTTL:             time.Minute,
				JobRenewInterval:        10 * time.Second,
				JobSweepInterval:        5 * time.Second,
				JobMaxAttempts:          4,
				JobMaxAge:               10 * time.Minute,
				JobRetention:            24 * time.Hour,
				JobRefreshCooldown:      time.Minute,
				DepartureRefreshWindow:  90 * time.Minute,
				JobMaxQueuedPerUser:     2,
				JobMaxQueued:            20,
			},
		},
		{
			name: "empty environment variables fall back to defaults",
			args: []string{"serve"},
			env: map[string]string{
				"API_ADDRESS":                "",
				"INTERNAL_ADDRESS":           "",
				"COOKIE_SECURE":              "",
				"SESSION_SLIDING_TTL":        "",
				"SESSION_MAX_TTL":            "",
				"AUTH_RATE_LIMIT":            "",
				"OIDC_ALLOWED_SUBS":          "",
				"AWC_BASE_URL":               "",
				"AWC_TIMEOUT":                "",
				"AWC_METAR_CACHE_MARGIN":     "",
				"AWC_METAR_CACHE_MAX":        "",
				"AWC_METAR_DEFAULT_INTERVAL": "",
				"AWC_TAF_CACHE_TTL":          "",
				"AWC_CACHE_RECHECK":          "",
				"AWC_MAX_CONCURRENCY":        "",
				"AWC_REQUESTS_PER_MINUTE":    "",
				"AWC_REQUEST_BURST":          "",
				"BRIEFING_MAX_STATIONS":      "",
			},
			expected: defaults,
		},
		{
			name: "whitespace environment variables fall back to defaults",
			args: []string{"serve"},
			env: map[string]string{
				"API_ADDRESS":                "   ",
				"INTERNAL_ADDRESS":           "\t ",
				"COOKIE_SECURE":              "   ",
				"SESSION_SLIDING_TTL":        "   ",
				"SESSION_MAX_TTL":            "   ",
				"AUTH_RATE_LIMIT":            "   ",
				"OIDC_ALLOWED_SUBS":          "   ",
				"AWC_BASE_URL":               "   ",
				"AWC_TIMEOUT":                "   ",
				"AWC_METAR_CACHE_MARGIN":     "   ",
				"AWC_METAR_CACHE_MAX":        "   ",
				"AWC_METAR_DEFAULT_INTERVAL": "   ",
				"AWC_TAF_CACHE_TTL":          "   ",
				"AWC_CACHE_RECHECK":          "   ",
				"AWC_MAX_CONCURRENCY":        "   ",
				"JOB_WORKERS":                "   ",
				"JOB_LEASE_TTL":              "   ",
				"JOB_MAX_ATTEMPTS":           "   ",
				"AWC_REQUESTS_PER_MINUTE":    "   ",
				"AWC_REQUEST_BURST":          "   ",
				"BRIEFING_MAX_STATIONS":      "   ",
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
				APIAddress:              ":8080",
				InternalAddress:         ":9090",
				CookieSecure:            false,
				SessionSlidingTTL:       720 * time.Hour,
				SessionMaxTTL:           2160 * time.Hour,
				AuthRateLimit:           5,
				AWCBaseURL:              "https://aviationweather.gov",
				AWCTimeout:              10 * time.Second,
				AWCMetarCacheMargin:     time.Minute,
				AWCMetarCacheMax:        20 * time.Minute,
				AWCMetarDefaultInterval: 30 * time.Minute,
				AWCTafCacheTTL:          40 * time.Minute,
				AWCCacheRecheck:         time.Minute,
				AWCMaxConcurrency:       8,
				AWCRequestsPerMinute:    60,
				AWCRequestBurst:         40,
				BriefingMaxStations:     20,
				JobWorkers:              2,
				JobPollInterval:         time.Second,
				JobLeaseTTL:             90 * time.Second,
				JobRenewInterval:        20 * time.Second,
				JobSweepInterval:        15 * time.Second,
				JobMaxAttempts:          3,
				JobMaxAge:               6 * time.Minute,
				JobRetention:            168 * time.Hour,
				JobRefreshCooldown:      15 * time.Second,
				DepartureRefreshWindow:  2 * time.Hour,
				JobMaxQueuedPerUser:     5,
				JobMaxQueued:            50,
			},
		},
		{
			name: "awc timeout at 19s within fetch deadline budget is accepted",
			args: []string{"serve"},
			env: map[string]string{
				"AWC_TIMEOUT": "19s",
			},
			expected: configuration.Config{
				APIAddress:              ":8080",
				InternalAddress:         ":9090",
				CookieSecure:            true,
				SessionSlidingTTL:       720 * time.Hour,
				SessionMaxTTL:           2160 * time.Hour,
				AuthRateLimit:           20,
				AWCBaseURL:              "https://aviationweather.gov",
				AWCTimeout:              19 * time.Second,
				AWCMetarCacheMargin:     time.Minute,
				AWCMetarCacheMax:        20 * time.Minute,
				AWCMetarDefaultInterval: 30 * time.Minute,
				AWCTafCacheTTL:          40 * time.Minute,
				AWCCacheRecheck:         time.Minute,
				AWCMaxConcurrency:       8,
				AWCRequestsPerMinute:    60,
				AWCRequestBurst:         40,
				BriefingMaxStations:     20,
				JobWorkers:              2,
				JobPollInterval:         time.Second,
				JobLeaseTTL:             90 * time.Second,
				JobRenewInterval:        20 * time.Second,
				JobSweepInterval:        15 * time.Second,
				JobMaxAttempts:          3,
				JobMaxAge:               6 * time.Minute,
				JobRetention:            168 * time.Hour,
				JobRefreshCooldown:      15 * time.Second,
				DepartureRefreshWindow:  2 * time.Hour,
				JobMaxQueuedPerUser:     5,
				JobMaxQueued:            50,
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
				APIAddress:              ":3",
				InternalAddress:         ":4",
				CookieSecure:            false,
				SessionSlidingTTL:       720 * time.Hour,
				SessionMaxTTL:           2160 * time.Hour,
				AuthRateLimit:           20,
				AWCBaseURL:              "https://aviationweather.gov",
				AWCTimeout:              10 * time.Second,
				AWCMetarCacheMargin:     time.Minute,
				AWCMetarCacheMax:        20 * time.Minute,
				AWCMetarDefaultInterval: 30 * time.Minute,
				AWCTafCacheTTL:          40 * time.Minute,
				AWCCacheRecheck:         time.Minute,
				AWCMaxConcurrency:       8,
				AWCRequestsPerMinute:    60,
				AWCRequestBurst:         40,
				BriefingMaxStations:     20,
				JobWorkers:              2,
				JobPollInterval:         time.Second,
				JobLeaseTTL:             90 * time.Second,
				JobRenewInterval:        20 * time.Second,
				JobSweepInterval:        15 * time.Second,
				JobMaxAttempts:          3,
				JobMaxAge:               6 * time.Minute,
				JobRetention:            168 * time.Hour,
				JobRefreshCooldown:      15 * time.Second,
				DepartureRefreshWindow:  2 * time.Hour,
				JobMaxQueuedPerUser:     5,
				JobMaxQueued:            50,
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

func TestParse_JobLimitsJustInside(t *testing.T) {
	clearEnv(t)
	t.Setenv("JOB_LEASE_TTL", "30001ms")
	t.Setenv("JOB_MAX_AGE", "120001ms")

	got, err := configuration.Parse([]string{"serve"})

	require.NoError(t, err)
	assert.Equal(t, 30001*time.Millisecond, got.Serve.JobLeaseTTL)
	assert.Equal(t, 120001*time.Millisecond, got.Serve.JobMaxAge)
}

func TestParse_RequestAndStationLimits(t *testing.T) {
	const bothNames = "awc_requests_per_minute (%s) and awc_request_burst (%s) must be positive and together at most 100"

	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "together 100", env: map[string]string{"AWC_REQUESTS_PER_MINUTE": "99", "AWC_REQUEST_BURST": "1"}},
		{name: "three stations", env: map[string]string{"BRIEFING_MAX_STATIONS": "3"}},
		{
			name: "together above 100",
			env:  map[string]string{"AWC_REQUESTS_PER_MINUTE": "61"},
			want: fmt.Sprintf(bothNames, "61", "40"),
		},
		{
			name: "no requests",
			env:  map[string]string{"AWC_REQUESTS_PER_MINUTE": "0"},
			want: fmt.Sprintf(bothNames, "0", "40"),
		},
		{
			name: "no burst",
			env:  map[string]string{"AWC_REQUEST_BURST": "0"},
			want: fmt.Sprintf(bothNames, "60", "0"),
		},
		{
			name: "negative requests",
			env:  map[string]string{"AWC_REQUESTS_PER_MINUTE": "-1"},
			want: fmt.Sprintf(bothNames, "-1", "40"),
		},
		{
			name: "negative burst",
			env:  map[string]string{"AWC_REQUEST_BURST": "-1"},
			want: fmt.Sprintf(bothNames, "60", "-1"),
		},
		{
			name: "negative stations",
			env:  map[string]string{"BRIEFING_MAX_STATIONS": "-1"},
			want: "briefing_max_stations must be at least 3",
		},
		{
			name: "a sum which overflows",
			env:  map[string]string{"AWC_REQUEST_BURST": strconv.Itoa(math.MaxInt)},
			want: fmt.Sprintf(bothNames, "60", strconv.Itoa(math.MaxInt)),
		},
		{
			name: "two stations",
			env:  map[string]string{"BRIEFING_MAX_STATIONS": "2"},
			want: "briefing_max_stations must be at least 3",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			_, err := configuration.Parse([]string{"serve"})

			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestParse_OperatorText(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		want string
		fail bool
	}{
		"empty":      {},
		"blank":      {text: " \n "},
		"multi line": {text: "Test club\n\nTest Street 1\n", want: "Test club\n\nTest Street 1"},
		"at limit":   {text: strings.Repeat("ä", 4000), want: strings.Repeat("ä", 4000)},
		"too long":   {text: strings.Repeat("a", 4001), fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("OPERATOR_TEXT", tc.text)

			got, err := configuration.Parse([]string{"serve"})

			if tc.fail {
				require.ErrorContains(t, err, "operator_text must be at most 4000 characters")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Serve.OperatorText)
		})
	}
}

func TestParse_MalformedTrustedProxy(t *testing.T) {
	for _, value := range []string{"proxy.example.test", "10.0.0.1", "10.0.0.0/8,10.0.0.0/33"} {
		t.Run(value, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("TRUSTED_PROXIES", value)

			_, err := configuration.Parse([]string{"serve"})

			require.ErrorContains(t, err, "trusted_proxies")
		})
	}
}

func TestParse_TrustedProxies(t *testing.T) {
	clearEnv(t)
	t.Setenv("TRUSTED_PROXIES", "10.42.0.0/16, fd00::/8,")

	cli, err := configuration.Parse([]string{"serve"})
	require.NoError(t, err)
	networks, err := cli.Serve.ProxyNetworks()
	require.NoError(t, err)
	require.Len(t, networks, 2)
	assert.Equal(t, "10.42.0.0/16", networks[0].String())
	assert.Equal(t, "fd00::/8", networks[1].String())

	cli, err = configuration.Parse([]string{"serve", "--trusted-proxies=192.0.2.0/24"})
	require.NoError(t, err)
	assert.Equal(t, []string{"192.0.2.0/24"}, cli.Serve.TrustedProxies)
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
			name: "check flag",
			args: []string{"seed", "--check"},
			expected: configuration.SeedConfig{
				Check: true,
			},
		},
		{
			name: "check has no environment variable",
			args: []string{"seed"},
			env: map[string]string{
				"CHECK":      "true",
				"SEED_CHECK": "true",
			},
			expected: configuration.SeedConfig{},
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
		{name: "invalid awc base url scheme", env: map[string]string{"AWC_BASE_URL": "ftp://awc.example.test"}},
		{
			name: "awc base url with userinfo",
			env:  map[string]string{"AWC_BASE_URL": "https://user:pass@awc.example.test"},
		},
		{name: "awc base url with query", env: map[string]string{"AWC_BASE_URL": "https://awc.example.test?foo=bar"}},
		{name: "awc base url with fragment", env: map[string]string{"AWC_BASE_URL": "https://awc.example.test#frag"}},
		{name: "non-positive awc timeout", env: map[string]string{"AWC_TIMEOUT": "0s"}},
		{
			name: "awc timeout 20s exceeds 40s fetch deadline budget with retries and backoff",
			env:  map[string]string{"AWC_TIMEOUT": "20s"},
		},
		{name: "awc timeout 21s exceeds fetch deadline budget", env: map[string]string{"AWC_TIMEOUT": "21s"}},
		{name: "negative awc metar cache margin", env: map[string]string{"AWC_METAR_CACHE_MARGIN": "-1s"}},
		{name: "zero awc metar cache max", env: map[string]string{"AWC_METAR_CACHE_MAX": "0s"}},
		{name: "zero awc metar default interval", env: map[string]string{"AWC_METAR_DEFAULT_INTERVAL": "0s"}},
		{name: "zero awc taf cache ttl", env: map[string]string{"AWC_TAF_CACHE_TTL": "0s"}},
		{name: "zero awc cache recheck", env: map[string]string{"AWC_CACHE_RECHECK": "0s"}},
		{name: "awc metar cache max below the recheck", env: map[string]string{"AWC_METAR_CACHE_MAX": "59s"}},
		{name: "awc taf cache ttl below the recheck", env: map[string]string{"AWC_TAF_CACHE_TTL": "59s"}},
		{name: "awc cache recheck above the metar cache max", env: map[string]string{"AWC_CACHE_RECHECK": "21m"}},
		{name: "zero awc max concurrency", env: map[string]string{"AWC_MAX_CONCURRENCY": "0"}},
		{name: "zero job workers", env: map[string]string{"JOB_WORKERS": "0"}},
		{name: "zero job poll interval", env: map[string]string{"JOB_POLL_INTERVAL": "0s"}},
		{name: "negative job lease ttl", env: map[string]string{"JOB_LEASE_TTL": "-1s"}},
		{name: "zero job renew interval", env: map[string]string{"JOB_RENEW_INTERVAL": "0s"}},
		{name: "negative job sweep interval", env: map[string]string{"JOB_SWEEP_INTERVAL": "-1s"}},
		{name: "zero job max attempts", env: map[string]string{"JOB_MAX_ATTEMPTS": "0"}},
		{name: "job max attempts beyond int32", env: map[string]string{"JOB_MAX_ATTEMPTS": "2147483648"}},
		{name: "zero job max age", env: map[string]string{"JOB_MAX_AGE": "0s"}},
		{name: "zero job retention", env: map[string]string{"JOB_RETENTION": "0s"}},
		{name: "zero departure refresh window", env: map[string]string{"DEPARTURE_REFRESH_WINDOW": "0s"}},
		{name: "departure refresh window above 3 h", env: map[string]string{"DEPARTURE_REFRESH_WINDOW": "181m"}},
		{name: "zero refresh cooldown", env: map[string]string{"JOB_REFRESH_COOLDOWN": "0s"}},
		{name: "zero queued jobs per user", env: map[string]string{"JOB_MAX_QUEUED_PER_USER": "0"}},
		{name: "zero queued jobs", env: map[string]string{"JOB_MAX_QUEUED": "0"}},
		{
			name: "job lease ttl equal to renew interval plus final transaction timeout",
			env:  map[string]string{"JOB_LEASE_TTL": "30s"},
		},
		{name: "job renew interval too close to lease ttl", env: map[string]string{"JOB_RENEW_INTERVAL": "81s"}},
		{name: "job sweep interval equal to lease ttl", env: map[string]string{"JOB_SWEEP_INTERVAL": "90s"}},
		{name: "job max age equal to all fetch deadlines", env: map[string]string{"JOB_MAX_AGE": "2m"}},
		{name: "job max attempts exceed max age", env: map[string]string{"JOB_MAX_ATTEMPTS": "9"}},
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

func TestValidateTimeoutBudget(t *testing.T) {
	t.Parallel()

	defaultBudget := configuration.TimeoutBudget{
		FetchDeadline:   briefing.DefaultFetchDeadline,
		AWCTimeout:      weather.DefaultAWCTimeout,
		AWCAttempts:     weather.DefaultMaxRetryAttempts,
		AWCRetryBackoff: weather.DefaultRetryBackoff,
	}

	t.Run("production defaults satisfy the retry budget", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, 40*time.Second, briefing.DefaultFetchDeadline)
		assert.Equal(t, 10*time.Second, weather.DefaultAWCTimeout)
		assert.Equal(t, 2, weather.DefaultMaxRetryAttempts)
		assert.Equal(t, 250*time.Millisecond, weather.DefaultRetryBackoff)
		require.NoError(t, configuration.ValidateTimeoutBudget(defaultBudget))
	})

	t.Run("awc timeout at exact fetch deadline budget passes", func(t *testing.T) {
		t.Parallel()
		b := defaultBudget
		b.AWCTimeout = 19875 * time.Millisecond
		require.NoError(t, configuration.ValidateTimeoutBudget(b))
	})

	invalidCases := []struct {
		name   string
		mutate func(*configuration.TimeoutBudget)
	}{
		{
			name:   "awc timeout 20s exceeds 40s fetch deadline with 2 attempts and 250ms backoff",
			mutate: func(b *configuration.TimeoutBudget) { b.AWCTimeout = 20 * time.Second },
		},
		{
			name:   "awc timeout 1ms past exact budget fails",
			mutate: func(b *configuration.TimeoutBudget) { b.AWCTimeout = 19876 * time.Millisecond },
		},
		{
			name:   "zero fetch deadline fails",
			mutate: func(b *configuration.TimeoutBudget) { b.FetchDeadline = 0 },
		},
		{
			name:   "zero AWC attempts fails",
			mutate: func(b *configuration.TimeoutBudget) { b.AWCAttempts = 0 },
		},
		{
			name:   "negative AWC retry backoff fails",
			mutate: func(b *configuration.TimeoutBudget) { b.AWCRetryBackoff = -time.Millisecond },
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := defaultBudget
			tc.mutate(&b)
			require.Error(t, configuration.ValidateTimeoutBudget(b))
		})
	}
}

func TestParse_LogLevel(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     string
		setEnv  bool
		want    slog.Level
		wantErr bool
	}{
		{name: "default info", args: []string{"serve"}, want: slog.LevelInfo},
		{name: "env debug", args: []string{"serve"}, env: "debug", setEnv: true, want: slog.LevelDebug},
		{name: "env uppercase warn", args: []string{"migrate"}, env: "WARN", setEnv: true, want: slog.LevelWarn},
		{name: "env error", args: []string{"seed"}, env: "error", setEnv: true, want: slog.LevelError},
		{name: "empty env falls back to info", args: []string{"serve"}, env: "   ", setEnv: true, want: slog.LevelInfo},
		{
			name:   "flag overrides env",
			args:   []string{"--log-level=debug", "serve"},
			env:    "error",
			setEnv: true,
			want:   slog.LevelDebug,
		},
		{name: "invalid level rejected", args: []string{"serve"}, env: "verbose", setEnv: true, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			if tc.setEnv {
				t.Setenv("LOG_LEVEL", tc.env)
			}
			cli, err := configuration.Parse(tc.args)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, cli.LogLevel)
		})
	}
}

func TestParse_CacheTimesEqualToRecheck(t *testing.T) {
	clearEnv(t)
	t.Setenv("AWC_METAR_CACHE_MAX", "1m")
	t.Setenv("AWC_TAF_CACHE_TTL", "1m")

	got, err := configuration.Parse([]string{"serve"})

	require.NoError(t, err)
	assert.Equal(t, time.Minute, got.Serve.AWCMetarCacheMax)
	assert.Equal(t, time.Minute, got.Serve.AWCTafCacheTTL)
}

func TestParse_SessionAndRateLimits(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "sliding 0", env: map[string]string{"SESSION_SLIDING_TTL": "0s"}, want: "session_sliding_ttl"},
		{name: "sliding negative", env: map[string]string{"SESSION_SLIDING_TTL": "-1h"}, want: "session_sliding_ttl"},
		{name: "maximum 0", env: map[string]string{"SESSION_MAX_TTL": "0s"}, want: "session_max_ttl"},
		{name: "maximum negative", env: map[string]string{"SESSION_MAX_TTL": "-1h"}, want: "session_max_ttl"},
		{name: "rate 0", env: map[string]string{"AUTH_RATE_LIMIT": "0"}, want: "auth_rate_limit"},
		{name: "rate negative", env: map[string]string{"AUTH_RATE_LIMIT": "-1"}, want: "auth_rate_limit"},
		{
			name: "sliding above the maximum",
			env:  map[string]string{"SESSION_SLIDING_TTL": "2h", "SESSION_MAX_TTL": "1h"},
			want: "session_sliding_ttl",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			_, err := configuration.Parse([]string{"serve"})

			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("sliding equal to the maximum", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("SESSION_SLIDING_TTL", "1h")
		t.Setenv("SESSION_MAX_TTL", "1h")

		_, err := configuration.Parse([]string{"serve"})

		require.NoError(t, err)
	})
}
