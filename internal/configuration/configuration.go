// Package configuration reads the command line and the environment.
package configuration

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alecthomas/kong"

	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
	"github.com/muhlba91/flight-briefing-backend/internal/weather"
)

const (
	// CommandServe starts the HTTP servers.
	CommandServe = "serve"
	// CommandMigrate applies database migrations and exits.
	CommandMigrate = "migrate"
	// CommandSeed loads a reference seed YAML file and exits.
	CommandSeed = "seed"

	defaultLogLevel            = "info"
	defaultAPIAddress          = ":8080"
	defaultInternalAddress     = ":9090"
	defaultSessionSlidingTTL   = 720 * time.Hour
	defaultSessionMaxTTL       = 2160 * time.Hour
	defaultAuthRateLimit       = 20
	defaultAWCBaseURL          = "https://aviationweather.gov"
	defaultAWCTimeout          = 10 * time.Second
	defaultAWCMetarMargin      = time.Minute
	defaultAWCMetarMax         = 20 * time.Minute
	defaultAWCMetarInterval    = 30 * time.Minute
	defaultAWCTafCacheTTL      = 40 * time.Minute
	defaultAWCCacheRecheck     = time.Minute
	defaultAWCMaxConcurrency   = 8
	maxAWCRequestsAndBurst     = 100 // AWC blocks clients above 100 requests per minute
	minBriefingStations        = 3   // a route has three aerodromes
	defaultJobWorkers          = 2
	defaultJobPollInterval     = time.Second
	defaultJobLeaseTTL         = 90 * time.Second
	defaultJobRenewInterval    = 20 * time.Second
	defaultJobSweepInterval    = 15 * time.Second
	defaultJobMaxAttempts      = 3
	defaultJobMaxAge           = 6 * time.Minute
	defaultJobRetention        = 168 * time.Hour
	defaultJobRefreshCooldown  = 15 * time.Second
	defaultJobMaxQueuedPerUser = 5
	defaultJobMaxQueued        = 50
	maxOperatorTextLength      = 4000
)

// TimeoutBudget holds the weather fetch deadline and the AWC retry budget checked at startup.
type TimeoutBudget struct {
	// FetchDeadline is the total weather fetch deadline for a briefing evaluation.
	FetchDeadline time.Duration
	// AWCTimeout is the per-request HTTP timeout for NOAA AWC fetches.
	AWCTimeout time.Duration
	// AWCAttempts is the maximum number of outbound HTTP attempts per AWC fetch.
	AWCAttempts int
	// AWCRetryBackoff is the wait duration before retrying a retryable AWC error.
	AWCRetryBackoff time.Duration
}

var errInvalidConfig = errors.New("invalid configuration")

// MigrateConfig is the configuration of the migrate command.
type MigrateConfig struct {
	// DatabaseOwnerURL is the PostgreSQL owner connection URL used to run migrations.
	DatabaseOwnerURL string `env:"DB_OWNER_URL" help:"PostgreSQL owner URL for migrations."`
}

// SeedConfig is the configuration of the seed command.
type SeedConfig struct {
	// DatabaseOwnerURL is the PostgreSQL owner connection URL used to load reference seeds.
	DatabaseOwnerURL string `env:"DB_OWNER_URL" help:"PostgreSQL owner URL for loading reference seeds."`
	// File is the path to the reference seed YAML file.
	File string `env:"SEED_FILE" help:"Path to the reference seed YAML file."`
	// AllowOlder permits loading a seed which is older than the current edition or which it replaced.
	AllowOlder bool `default:"false" env:"SEED_ALLOW_OLDER" help:"Allow loading a seed which is older than the current edition or which it replaced."`
	// Check shows what a load of the file would change and writes nothing, defaults to false. It has no environment
	// variable.
	Check bool `default:"false" help:"Show what loading the file would change and write nothing."`
}

// Config is the configuration of the serve command.
type Config struct {
	// APIAddress is the listen address of the public API, defaults to ":8080".
	APIAddress string `default:"${api_address}" env:"API_ADDRESS" help:"Listen address of the API."`
	// InternalAddress is the listen address of health and metrics, defaults to ":9090".
	InternalAddress string `default:"${internal_address}" env:"INTERNAL_ADDRESS" help:"Listen address of health and metrics."`
	// DatabaseAppURL is the PostgreSQL app connection URL used while serving requests.
	DatabaseAppURL string `env:"DB_APP_URL" help:"PostgreSQL app URL for serving requests."`
	// OIDCIssuerURL is the OIDC discovery issuer URL.
	OIDCIssuerURL string `env:"OIDC_ISSUER_URL" help:"OIDC issuer URL."`
	// OIDCClientID is the OIDC client identifier.
	OIDCClientID string `env:"OIDC_CLIENT_ID" help:"OIDC client ID."`
	// OIDCClientSecret is the OIDC client secret.
	OIDCClientSecret string `env:"OIDC_CLIENT_SECRET" help:"OIDC client secret."`
	// OIDCRedirectURL is the OIDC callback URL.
	OIDCRedirectURL string `env:"OIDC_REDIRECT_URL" help:"OIDC redirect callback URL."`
	// OIDCAllowedSubs is the allow-list of OIDC subject identifiers permitted to sign in.
	OIDCAllowedSubs []string `env:"OIDC_ALLOWED_SUBS" help:"Allowed OIDC subject identifiers."`
	// CookieSecure marks session cookies as Secure, defaults to true.
	CookieSecure bool `default:"true" env:"COOKIE_SECURE" help:"Set Secure attribute on session cookies." negatable:""`
	// SessionSlidingTTL is the sliding session expiration duration, defaults to 720h.
	SessionSlidingTTL time.Duration `default:"${session_sliding_ttl}" env:"SESSION_SLIDING_TTL" help:"Sliding session lifetime."`
	// SessionMaxTTL is the hard maximum session lifetime, defaults to 2160h.
	SessionMaxTTL time.Duration `default:"${session_max_ttl}" env:"SESSION_MAX_TTL" help:"Maximum session lifetime."`
	// AuthRateLimit is the maximum number of auth requests per minute per client, defaults to 20.
	AuthRateLimit int `default:"${auth_rate_limit}" env:"AUTH_RATE_LIMIT" help:"Maximum auth requests per minute per client."`
	// TrustedProxies are the CIDRs of the proxies whose X-Forwarded-For names the client. They replace the default,
	// which is loopback only.
	TrustedProxies []string `env:"TRUSTED_PROXIES" help:"CIDRs of trusted proxies, loopback if empty."`
	// AWCBaseURL is the NOAA Aviation Weather Center API root URL, defaults to "https://aviationweather.gov".
	AWCBaseURL string `default:"${awc_base_url}" env:"AWC_BASE_URL" help:"Base URL of the NOAA Aviation Weather Center API."`
	// AWCTimeout is the per-request HTTP timeout for AWC fetches, defaults to 10s.
	AWCTimeout time.Duration `default:"${awc_timeout}" env:"AWC_TIMEOUT" help:"Per-request timeout for NOAA AWC fetches."`
	// AWCMetarCacheMargin is added to the time the next METAR is due, defaults to 1m.
	AWCMetarCacheMargin time.Duration `default:"${awc_metar_cache_margin}" env:"AWC_METAR_CACHE_MARGIN" help:"Time added to the time the next METAR is due."`
	// AWCMetarCacheMax is the longest a METAR is cached after its fetch, defaults to 20m.
	AWCMetarCacheMax time.Duration `default:"${awc_metar_cache_max}" env:"AWC_METAR_CACHE_MAX" help:"Longest time a METAR is cached."`
	// AWCMetarDefaultInterval is the report interval of a station without a known one, defaults to 30m.
	AWCMetarDefaultInterval time.Duration `default:"${awc_metar_default_interval}" env:"AWC_METAR_DEFAULT_INTERVAL" help:"METAR interval of a station without a known one."`
	// AWCTafCacheTTL is the longest a TAF is cached after its fetch, defaults to 40m.
	AWCTafCacheTTL time.Duration `default:"${awc_taf_cache_ttl}" env:"AWC_TAF_CACHE_TTL" help:"Longest time a TAF is cached."`
	// AWCCacheRecheck is the shortest a fetched answer is cached, defaults to 1m.
	AWCCacheRecheck time.Duration `default:"${awc_cache_recheck}" env:"AWC_CACHE_RECHECK" help:"Shortest time a weather answer is cached."`
	// AWCMaxConcurrency is the maximum number of concurrent outbound AWC requests, defaults to 8.
	AWCMaxConcurrency int `default:"${awc_max_concurrency}" env:"AWC_MAX_CONCURRENCY" help:"Maximum concurrent outbound AWC requests."`
	// AWCRequestsPerMinute is the rate of outbound AWC requests, defaults to 60.
	AWCRequestsPerMinute int `default:"${awc_requests_per_minute}" env:"AWC_REQUESTS_PER_MINUTE" help:"NOAA AWC requests per minute."`
	// AWCRequestBurst is the number of AWC requests which may be sent at once, defaults to 40.
	AWCRequestBurst int `default:"${awc_request_burst}" env:"AWC_REQUEST_BURST" help:"NOAA AWC requests which may be sent at once."`
	// BriefingMaxStations is the number of weather stations one briefing uses at most, defaults to 20.
	BriefingMaxStations int `default:"${briefing_max_stations}" env:"BRIEFING_MAX_STATIONS" help:"Weather stations a briefing uses at most."`
	// JobWorkers is the number of briefing jobs run at the same time, defaults to 2.
	JobWorkers int `default:"${job_workers}" env:"JOB_WORKERS" help:"Briefing jobs run at the same time."`
	// JobPollInterval is the wait before an idle worker looks for a queued job again, defaults to 1s.
	JobPollInterval time.Duration `default:"${job_poll_interval}" env:"JOB_POLL_INTERVAL" help:"Wait before an idle worker looks for a job."`
	// JobLeaseTTL is how long a claimed job stays with its worker without renewal, defaults to 90s.
	JobLeaseTTL time.Duration `default:"${job_lease_ttl}" env:"JOB_LEASE_TTL" help:"Lease lifetime of a claimed job."`
	// JobRenewInterval is the time between lease renewals of a running job, defaults to 20s.
	JobRenewInterval time.Duration `default:"${job_renew_interval}" env:"JOB_RENEW_INTERVAL" help:"Time between lease renewals."`
	// JobSweepInterval is the time between sweeps of stale and old jobs and expired sessions, and queue measurements,
	// defaults to 15s.
	JobSweepInterval time.Duration `default:"${job_sweep_interval}" env:"JOB_SWEEP_INTERVAL" help:"Time between sweeps of stale and old jobs and expired sessions, and queue measurements."`
	// JobMaxAttempts is the number of claims after which a job fails, defaults to 3.
	JobMaxAttempts int32 `default:"${job_max_attempts}" env:"JOB_MAX_ATTEMPTS" help:"Attempts after which a job fails."`
	// JobMaxAge is the time from enqueue after which a job expires, defaults to 6m.
	JobMaxAge time.Duration `default:"${job_max_age}" env:"JOB_MAX_AGE" help:"Time after which a job expires."`
	// JobRetention is how long a finished job is kept, defaults to 168h.
	JobRetention time.Duration `default:"${job_retention}" env:"JOB_RETENTION" help:"Time a finished job is kept."`
	// JobRefreshCooldown is the time after a successful job of a flight before the next refresh, defaults to 15s.
	JobRefreshCooldown time.Duration `default:"${job_refresh_cooldown}" env:"JOB_REFRESH_COOLDOWN" help:"Time after a successful job before the flight can be refreshed."`
	// DepartureRefreshWindow is the time before ETD from which a departure rests on the METAR, defaults to 2h and at
	// most 3h.
	DepartureRefreshWindow time.Duration `default:"${departure_refresh_window}" env:"DEPARTURE_REFRESH_WINDOW" help:"Time before departure from which a current METAR is required, at most 3h."`
	// JobMaxQueuedPerUser is the number of queued jobs one user may have, defaults to 5.
	JobMaxQueuedPerUser int `default:"${job_max_queued_per_user}" env:"JOB_MAX_QUEUED_PER_USER" help:"Queued jobs one user may have."`
	// JobMaxQueued is the number of queued jobs of all users, defaults to 50.
	JobMaxQueued int `default:"${job_max_queued}" env:"JOB_MAX_QUEUED" help:"Queued jobs of all users."`
	// OperatorText is the plain text about the operator which anyone can read without a session, empty by default and
	// at most 4000 characters.
	OperatorText string `env:"OPERATOR_TEXT" help:"Public plain text about the operator, shown without sign-in."`
}

// ProxyNetworks returns the networks of TrustedProxies.
func (c Config) ProxyNetworks() ([]*net.IPNet, error) {
	var networks []*net.IPNet
	for _, cidr := range c.TrustedProxies {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, fmt.Errorf("%w: trusted_proxies: %w", errInvalidConfig, err)
		}
		networks = append(networks, network)
	}
	return networks, nil
}

// CLI holds the selected subcommand and its parsed configuration.
type CLI struct {
	// Command is the selected subcommand name ("serve", "migrate" or "seed").
	Command string
	// LogLevel is the parsed minimum structured log level.
	LogLevel slog.Level
	// Serve holds the configuration for the serve command.
	Serve Config
	// Migrate holds the configuration for the migrate command.
	Migrate MigrateConfig
	// Seed holds the configuration for the seed command.
	Seed SeedConfig
}

type commandLine struct {
	LogLevel string `default:"${log_level}" env:"LOG_LEVEL" help:"Log level (debug, info, warn, error)."`

	Serve   Config        `cmd:"" help:"Serve the API and the internal port."`
	Migrate MigrateConfig `cmd:"" help:"Apply PostgreSQL migrations and exit."`
	Seed    SeedConfig    `cmd:"" help:"Load a reference seed YAML file and exit."`
}

// Parse reads the command and its configuration from the arguments. Flags take precedence over environment variables.
// --help prints the usage and ends the process.
// args: The arguments of the program, starting with the command.
func Parse(args []string) (*CLI, error) {
	line := &commandLine{}
	parser, err := kong.New(
		line,
		kong.Name("flight-briefing-backend"),
		kong.Resolvers(emptyEnvFallbackResolver()),
		kong.Vars{
			"log_level":                  defaultLogLevel,
			"api_address":                defaultAPIAddress,
			"internal_address":           defaultInternalAddress,
			"session_sliding_ttl":        defaultSessionSlidingTTL.String(),
			"session_max_ttl":            defaultSessionMaxTTL.String(),
			"auth_rate_limit":            strconv.Itoa(defaultAuthRateLimit),
			"awc_base_url":               defaultAWCBaseURL,
			"awc_timeout":                defaultAWCTimeout.String(),
			"awc_metar_cache_margin":     defaultAWCMetarMargin.String(),
			"awc_metar_cache_max":        defaultAWCMetarMax.String(),
			"awc_metar_default_interval": defaultAWCMetarInterval.String(),
			"awc_taf_cache_ttl":          defaultAWCTafCacheTTL.String(),
			"awc_cache_recheck":          defaultAWCCacheRecheck.String(),
			"awc_max_concurrency":        strconv.Itoa(defaultAWCMaxConcurrency),
			"awc_requests_per_minute":    strconv.Itoa(weather.DefaultRequestsPerMinute),
			"awc_request_burst":          strconv.Itoa(weather.DefaultRequestBurst),
			"briefing_max_stations":      strconv.Itoa(briefing.DefaultMaxStations),
			"job_workers":                strconv.Itoa(defaultJobWorkers),
			"job_poll_interval":          defaultJobPollInterval.String(),
			"job_lease_ttl":              defaultJobLeaseTTL.String(),
			"job_renew_interval":         defaultJobRenewInterval.String(),
			"job_sweep_interval":         defaultJobSweepInterval.String(),
			"job_max_attempts":           strconv.Itoa(defaultJobMaxAttempts),
			"job_max_age":                defaultJobMaxAge.String(),
			"job_retention":              defaultJobRetention.String(),
			"job_refresh_cooldown":       defaultJobRefreshCooldown.String(),
			"departure_refresh_window":   briefing.DefaultRefreshWindow.String(),
			"job_max_queued_per_user":    strconv.Itoa(defaultJobMaxQueuedPerUser),
			"job_max_queued":             strconv.Itoa(defaultJobMaxQueued),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create the command line parser: %w", err)
	}
	kctx, err := parser.Parse(args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse the command line: %w", err)
	}

	logLevel, err := logging.ParseLevel(line.LogLevel)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errInvalidConfig, err)
	}

	serve := line.Serve
	serve.APIAddress = cmp.Or(strings.TrimSpace(serve.APIAddress), defaultAPIAddress)
	serve.InternalAddress = cmp.Or(strings.TrimSpace(serve.InternalAddress), defaultInternalAddress)
	serve.AWCBaseURL = cmp.Or(strings.TrimSpace(serve.AWCBaseURL), defaultAWCBaseURL)
	serve.OperatorText = strings.TrimSpace(serve.OperatorText)
	serve.OIDCAllowedSubs = cleanStrings(serve.OIDCAllowedSubs)
	serve.TrustedProxies = cleanStrings(serve.TrustedProxies)

	if kctx.Command() == CommandServe {
		if err = validateServeConfig(serve); err != nil {
			return nil, err
		}
	}

	return &CLI{
		Command:  kctx.Command(),
		LogLevel: logLevel,
		Serve:    serve,
		Migrate:  line.Migrate,
		Seed:     line.Seed,
	}, nil
}

func validateServeConfig(cfg Config) error {
	if err := validateAuthConfig(cfg); err != nil {
		return err
	}
	if _, err := cfg.ProxyNetworks(); err != nil {
		return err
	}
	parsed, err := url.Parse(cfg.AWCBaseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%w: awc_base_url must be an http or https URL with a host", errInvalidConfig)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("%w: awc_base_url must not contain userinfo, query, or fragment", errInvalidConfig)
	}
	if cfg.AWCTimeout <= 0 {
		return fmt.Errorf("%w: awc_timeout must be positive", errInvalidConfig)
	}
	if err = ValidateTimeoutBudget(TimeoutBudget{
		FetchDeadline:   briefing.DefaultFetchDeadline,
		AWCTimeout:      cfg.AWCTimeout,
		AWCAttempts:     weather.DefaultMaxRetryAttempts,
		AWCRetryBackoff: weather.DefaultRetryBackoff,
	}); err != nil {
		return err
	}
	if err = validateCacheConfig(cfg); err != nil {
		return err
	}
	if cfg.AWCMaxConcurrency <= 0 {
		return fmt.Errorf("%w: awc_max_concurrency must be positive", errInvalidConfig)
	}
	// written as a difference, so that huge values cannot overflow
	if cfg.AWCRequestsPerMinute <= 0 || cfg.AWCRequestBurst <= 0 ||
		cfg.AWCRequestBurst > maxAWCRequestsAndBurst-cfg.AWCRequestsPerMinute {
		return fmt.Errorf(
			"%w: awc_requests_per_minute (%d) and awc_request_burst (%d) must be positive and together at most %d",
			errInvalidConfig, cfg.AWCRequestsPerMinute, cfg.AWCRequestBurst, maxAWCRequestsAndBurst,
		)
	}
	if cfg.BriefingMaxStations < minBriefingStations {
		return fmt.Errorf("%w: briefing_max_stations must be at least %d", errInvalidConfig, minBriefingStations)
	}
	if utf8.RuneCountInString(cfg.OperatorText) > maxOperatorTextLength {
		return fmt.Errorf("%w: operator_text must be at most %d characters", errInvalidConfig, maxOperatorTextLength)
	}
	return validateJobConfig(cfg)
}

func validateAuthConfig(cfg Config) error {
	if cfg.SessionSlidingTTL <= 0 {
		return fmt.Errorf("%w: session_sliding_ttl must be positive", errInvalidConfig)
	}
	if cfg.SessionMaxTTL <= 0 {
		return fmt.Errorf("%w: session_max_ttl must be positive", errInvalidConfig)
	}
	if cfg.SessionSlidingTTL > cfg.SessionMaxTTL {
		return fmt.Errorf("%w: session_sliding_ttl (%s) must be at most session_max_ttl (%s)",
			errInvalidConfig, cfg.SessionSlidingTTL, cfg.SessionMaxTTL)
	}
	if cfg.AuthRateLimit <= 0 {
		return fmt.Errorf("%w: auth_rate_limit must be positive", errInvalidConfig)
	}
	return nil
}

func validateCacheConfig(cfg Config) error {
	if cfg.AWCMetarCacheMargin < 0 {
		return fmt.Errorf("%w: awc_metar_cache_margin must not be negative", errInvalidConfig)
	}
	settings := []struct {
		name    string
		value   time.Duration
		atLeast time.Duration
	}{
		{name: "awc_cache_recheck", value: cfg.AWCCacheRecheck},
		{name: "awc_metar_default_interval", value: cfg.AWCMetarDefaultInterval},
		{name: "awc_metar_cache_max", value: cfg.AWCMetarCacheMax, atLeast: cfg.AWCCacheRecheck},
		{name: "awc_taf_cache_ttl", value: cfg.AWCTafCacheTTL, atLeast: cfg.AWCCacheRecheck},
	}
	for _, setting := range settings {
		if setting.value <= 0 {
			return fmt.Errorf("%w: %s must be positive", errInvalidConfig, setting.name)
		}
		if setting.value < setting.atLeast {
			return fmt.Errorf("%w: %s (%s) must be at least awc_cache_recheck (%s)",
				errInvalidConfig, setting.name, setting.value, cfg.AWCCacheRecheck)
		}
	}
	return nil
}

func validateJobConfig(cfg Config) error {
	positive := []struct {
		name  string
		value int64
	}{
		{name: "job_workers", value: int64(cfg.JobWorkers)},
		{name: "job_poll_interval", value: int64(cfg.JobPollInterval)},
		{name: "job_lease_ttl", value: int64(cfg.JobLeaseTTL)},
		{name: "job_renew_interval", value: int64(cfg.JobRenewInterval)},
		{name: "job_sweep_interval", value: int64(cfg.JobSweepInterval)},
		{name: "job_max_attempts", value: int64(cfg.JobMaxAttempts)},
		{name: "job_max_age", value: int64(cfg.JobMaxAge)},
		{name: "job_retention", value: int64(cfg.JobRetention)},
		{name: "job_refresh_cooldown", value: int64(cfg.JobRefreshCooldown)},
		{name: "job_max_queued_per_user", value: int64(cfg.JobMaxQueuedPerUser)},
		{name: "job_max_queued", value: int64(cfg.JobMaxQueued)},
		{name: "departure_refresh_window", value: int64(cfg.DepartureRefreshWindow)},
	}
	for _, setting := range positive {
		if setting.value <= 0 {
			return fmt.Errorf("%w: %s must be positive", errInvalidConfig, setting.name)
		}
	}
	if cfg.DepartureRefreshWindow > briefing.MaxRefreshWindow {
		return fmt.Errorf("%w: departure_refresh_window (%s) must be at most %s",
			errInvalidConfig, cfg.DepartureRefreshWindow, briefing.MaxRefreshWindow)
	}
	// written as differences and quotients, so that huge values cannot overflow
	if cfg.JobLeaseTTL-cfg.JobRenewInterval <= briefing.JobFinalizeTimeout {
		return fmt.Errorf(
			"%w: job_lease_ttl (%s) must exceed job_renew_interval (%s) + the final transaction timeout (%s)",
			errInvalidConfig,
			cfg.JobLeaseTTL,
			cfg.JobRenewInterval,
			briefing.JobFinalizeTimeout,
		)
	}
	if cfg.JobSweepInterval >= cfg.JobLeaseTTL {
		return fmt.Errorf(
			"%w: job_sweep_interval (%s) must be shorter than job_lease_ttl (%s)",
			errInvalidConfig,
			cfg.JobSweepInterval,
			cfg.JobLeaseTTL,
		)
	}
	if time.Duration(cfg.JobMaxAttempts) > (cfg.JobMaxAge-1)/briefing.DefaultFetchDeadline {
		return fmt.Errorf(
			"%w: job_max_age (%s) must exceed job_max_attempts (%d) * fetch deadline (%s)",
			errInvalidConfig,
			cfg.JobMaxAge,
			cfg.JobMaxAttempts,
			briefing.DefaultFetchDeadline,
		)
	}
	return nil
}

// ValidateTimeoutBudget enforces that the outbound AWC retry budget fits into the weather fetch deadline of a briefing.
// budget: The timeout budget parameters to verify.
func ValidateTimeoutBudget(budget TimeoutBudget) error {
	if budget.FetchDeadline <= 0 ||
		budget.AWCTimeout <= 0 ||
		budget.AWCAttempts <= 0 ||
		budget.AWCRetryBackoff < 0 {
		return fmt.Errorf("%w: timeout budget parameters must be positive", errInvalidConfig)
	}
	if budget.FetchDeadline < budget.AWCRetryBackoff ||
		budget.AWCTimeout > (budget.FetchDeadline-budget.AWCRetryBackoff)/time.Duration(budget.AWCAttempts) {
		return fmt.Errorf(
			"%w: fetch deadline (%s) must be at least awc_timeout (%s) * %d attempts + retry backoff (%s)",
			errInvalidConfig,
			budget.FetchDeadline,
			budget.AWCTimeout,
			budget.AWCAttempts,
			budget.AWCRetryBackoff,
		)
	}
	return nil
}

// emptyEnvFallbackResolver treats set-but-empty or whitespace-only environment variables as unset,
// falling back to any later non-empty env var or the flag's declared default without mutating process env.
func emptyEnvFallbackResolver() kong.Resolver {
	return kong.ResolverFunc(func(_ *kong.Context, _ *kong.Path, flag *kong.Flag) (any, error) {
		if len(flag.Tag.Envs) == 0 {
			return nil, nil
		}
		sawEmpty := false
		for _, env := range flag.Tag.Envs {
			val, ok := os.LookupEnv(env)
			if !ok {
				continue
			}
			if strings.TrimSpace(val) != "" {
				if sawEmpty {
					return val, nil
				}
				return nil, nil
			}
			sawEmpty = true
		}
		if !sawEmpty {
			return nil, nil
		}
		if flag.HasDefault {
			return flag.Default, nil
		}
		if flag.Target.Kind() == reflect.String {
			return "", nil
		}
		return nil, nil
	})
}

func cleanStrings(items []string) []string {
	var cleaned []string
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned
}
