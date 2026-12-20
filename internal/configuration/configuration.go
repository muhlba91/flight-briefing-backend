// Package configuration reads the command line and the environment.
package configuration

import (
	"cmp"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/kong"
)

const (
	// CommandServe starts the HTTP servers.
	CommandServe = "serve"
	// CommandMigrate applies database migrations and exits.
	CommandMigrate = "migrate"
	// CommandSeed loads a reference seed YAML file and exits.
	CommandSeed = "seed"

	defaultAPIAddress        = ":8080"
	defaultInternalAddress   = ":9090"
	defaultSessionSlidingTTL = 720 * time.Hour
	defaultSessionMaxTTL     = 2160 * time.Hour
	defaultAuthRateLimit     = 20
)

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
	// AllowOlder permits loading a seed whose valid-from date is older than the current edition.
	AllowOlder bool `default:"false" env:"SEED_ALLOW_OLDER" help:"Allow loading a seed whose valid-from date is older than the current edition."`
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
}

// CLI holds the selected subcommand and its parsed configuration.
type CLI struct {
	// Command is the selected subcommand name ("serve", "migrate" or "seed").
	Command string
	// Serve holds the configuration for the serve command.
	Serve Config
	// Migrate holds the configuration for the migrate command.
	Migrate MigrateConfig
	// Seed holds the configuration for the seed command.
	Seed SeedConfig
}

type commandLine struct {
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
			"api_address":         defaultAPIAddress,
			"internal_address":    defaultInternalAddress,
			"session_sliding_ttl": defaultSessionSlidingTTL.String(),
			"session_max_ttl":     defaultSessionMaxTTL.String(),
			"auth_rate_limit":     strconv.Itoa(defaultAuthRateLimit),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create the command line parser: %w", err)
	}
	kctx, err := parser.Parse(args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse the command line: %w", err)
	}

	serve := line.Serve
	serve.APIAddress = cmp.Or(strings.TrimSpace(serve.APIAddress), defaultAPIAddress)
	serve.InternalAddress = cmp.Or(strings.TrimSpace(serve.InternalAddress), defaultInternalAddress)
	serve.SessionSlidingTTL = cmp.Or(serve.SessionSlidingTTL, defaultSessionSlidingTTL)
	serve.SessionMaxTTL = cmp.Or(serve.SessionMaxTTL, defaultSessionMaxTTL)
	serve.AuthRateLimit = cmp.Or(serve.AuthRateLimit, defaultAuthRateLimit)
	serve.OIDCAllowedSubs = cleanStrings(serve.OIDCAllowedSubs)

	return &CLI{
		Command: kctx.Command(),
		Serve:   serve,
		Migrate: line.Migrate,
		Seed:    line.Seed,
	}, nil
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
