# Development

[mise](https://mise.jdx.dev) installs the tools pinned in `mise.toml`. Set up once:

```bash
# install the pinned tools
mise trust
mise install
# install the commit hooks
pre-commit install
```

## Run

Start PostgreSQL 19 and [Dex](https://dexidp.io) locally with [Podman](https://podman.io), apply migrations, load a reference seed, then start the server:

```bash
# start local PostgreSQL and Dex on 127.0.0.1:5432 and 127.0.0.1:5556
podman compose up -d postgres dex
# apply embedded SQL migrations
DB_OWNER_URL="postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing?sslmode=disable" \
  go run ./cmd/flight-briefing-backend migrate
# load the synthetic reference seed fixture (or point --file at a local seed YAML file)
DB_OWNER_URL="postgres://flight_briefing_owner@127.0.0.1:5432/flight_briefing?sslmode=disable" \
  go run ./cmd/flight-briefing-backend seed --file deploy/dev/seed-fixture.yaml
# serve on :8080 (API) and :9090 (health, readiness, status and metrics)
# use http://localhost:5173/api/auth/callback for full-stack local login via the Vite dev server;
# standalone backend tests (OIDC_TEST_DEX=1 make test) use http://127.0.0.1:8080/api/auth/callback
DB_APP_URL="postgres://flight_briefing_app@127.0.0.1:5432/flight_briefing?sslmode=disable" \
  OIDC_ISSUER_URL="http://127.0.0.1:5556/dex" \
  OIDC_CLIENT_ID="flight-briefing-local" \
  OIDC_CLIENT_SECRET="local-dev-secret-not-for-prod" \
  OIDC_REDIRECT_URL="http://localhost:5173/api/auth/callback" \
  OIDC_ALLOWED_SUBS="CiQwMTk0YjhjMC0wMDAwLTcwMDAtODAwMC0wMDAwMDAwMDAwMDESBWxvY2Fs" \
  COOKIE_SECURE="false" \
  make run
```

List all flags for each subcommand with `go run ./cmd/flight-briefing-backend serve --help`, `go run ./cmd/flight-briefing-backend migrate --help` and `go run ./cmd/flight-briefing-backend seed --help`. A flag takes precedence over its environment variable; an empty variable counts as unset. `/readyz` on the internal port returns 200 only when PostgreSQL is reachable and its applied schema version is at least the version embedded in the binary (a newer schema is accepted). `/status` reports `missing` until `seed` has loaded a reference file.

| Subcommand | Flag | Environment variable | Default |
| --- | --- | --- | --- |
| all | `--log-level` | `LOG_LEVEL` | `info` |
| `migrate` | `--database-owner-url` | `DB_OWNER_URL` | none |
| `seed` | `--database-owner-url` | `DB_OWNER_URL` | none |
| `seed` | `--file` | `SEED_FILE` | none |
| `seed` | `--allow-older` | `SEED_ALLOW_OLDER` | `false` |
| `seed` | `--check` | none | `false` |
| `serve` | `--api-address` | `API_ADDRESS` | `:8080` |
| `serve` | `--internal-address` | `INTERNAL_ADDRESS` | `:9090` |
| `serve` | `--database-app-url` | `DB_APP_URL` | none |
| `serve` | `--oidc-issuer-url` | `OIDC_ISSUER_URL` | none |
| `serve` | `--oidc-client-id` | `OIDC_CLIENT_ID` | none |
| `serve` | `--oidc-client-secret` | `OIDC_CLIENT_SECRET` | none |
| `serve` | `--oidc-redirect-url` | `OIDC_REDIRECT_URL` | none |
| `serve` | `--oidc-allowed-subs` | `OIDC_ALLOWED_SUBS` | none |
| `serve` | `--cookie-secure` | `COOKIE_SECURE` | `true` |
| `serve` | `--session-sliding-ttl` | `SESSION_SLIDING_TTL` | `720h` |
| `serve` | `--session-max-ttl` | `SESSION_MAX_TTL` | `2160h` |
| `serve` | `--auth-rate-limit` | `AUTH_RATE_LIMIT` | `20` (requests/min per IPv4 address or IPv6 `/64`) |
| `serve` | `--trusted-proxies` | `TRUSTED_PROXIES` | loopback |
| `serve` | `--awc-base-url` | `AWC_BASE_URL` | `https://aviationweather.gov` |
| `serve` | `--awc-timeout` | `AWC_TIMEOUT` | `10s` (max `19875ms`) |
| `serve` | `--awc-metar-cache-margin` | `AWC_METAR_CACHE_MARGIN` | `1m` |
| `serve` | `--awc-metar-cache-max` | `AWC_METAR_CACHE_MAX` | `20m` |
| `serve` | `--awc-metar-default-interval` | `AWC_METAR_DEFAULT_INTERVAL` | `30m` |
| `serve` | `--awc-taf-cache-ttl` | `AWC_TAF_CACHE_TTL` | `40m` |
| `serve` | `--awc-cache-recheck` | `AWC_CACHE_RECHECK` | `1m` |
| `serve` | `--awc-max-concurrency` | `AWC_MAX_CONCURRENCY` | `8` |
| `serve` | `--awc-requests-per-minute` | `AWC_REQUESTS_PER_MINUTE` | `60` |
| `serve` | `--awc-request-burst` | `AWC_REQUEST_BURST` | `40` |
| `serve` | `--briefing-max-stations` | `BRIEFING_MAX_STATIONS` | `20` |
| `serve` | `--job-workers` | `JOB_WORKERS` | `2` |
| `serve` | `--job-poll-interval` | `JOB_POLL_INTERVAL` | `1s` |
| `serve` | `--job-lease-ttl` | `JOB_LEASE_TTL` | `90s` |
| `serve` | `--job-renew-interval` | `JOB_RENEW_INTERVAL` | `20s` |
| `serve` | `--job-sweep-interval` | `JOB_SWEEP_INTERVAL` | `15s` |
| `serve` | `--job-max-attempts` | `JOB_MAX_ATTEMPTS` | `3` |
| `serve` | `--job-max-age` | `JOB_MAX_AGE` | `6m` |
| `serve` | `--job-retention` | `JOB_RETENTION` | `168h` |
| `serve` | `--job-refresh-cooldown` | `JOB_REFRESH_COOLDOWN` | `15s` |
| `serve` | `--departure-refresh-window` | `DEPARTURE_REFRESH_WINDOW` | `2h` |
| `serve` | `--job-max-queued-per-user` | `JOB_MAX_QUEUED_PER_USER` | `5` |
| `serve` | `--job-max-queued` | `JOB_MAX_QUEUED` | `50` |

### Reference Seed

The container image contains no seed file. In a deployment, mount a seed YAML file and run `flight-briefing-backend seed --file <path>` with `DB_OWNER_URL` after `migrate`. `deploy/dev/seed-fixture.yaml` shows the expected seed schema and is used for local runs and tests.

Cited-edition immutability, canonical hashing, in-place `edition_valid_to` updates, `-r2` fixes and `--allow-older` rollbacks are documented in [`maintenance.md`](maintenance.md#seed-immutability-and-rollback); `maintenance.md` also has the field-by-field seed and rule upkeep details.

### Containers

`compose.yaml` runs PostgreSQL and Dex by default. The `container` profile builds and runs `migrate`, `seed` (with `deploy/dev/seed-fixture.yaml`) and `backend` against PostgreSQL with all ports bound to loopback as a container smoke test without browser OIDC login (for full login, run the backend on the host against `postgres` and `dex`):

```bash
# smoke-test PostgreSQL, migrate, seed and the backend container (no browser login)
podman compose --profile container up --build
# stop and remove the containers, network and volume
podman compose --profile container down --volumes
```

> [!NOTE]
> `podman compose` needs a compose provider such as `podman-compose`, and on macOS a started Podman machine.

## Build and Generate

```bash
# binary in bin/
make build
# remove the build and test output
make clean
# server code from api/openapi.yaml and queries from internal/db/queries/*.sql
make generate
```

## Checks

```bash
# linters, tests, govulncheck, generated code, Trivy scan and secret scan
make check
# fuzz each target for FUZZTIME (default 30s), not part of CI
make fuzz FUZZTIME=2m
# include the real Dex OIDC end-to-end test (requires local postgres and dex running)
OIDC_TEST_DEX=1 make test
# every hook on every file
pre-commit run --all-files
```

`make test` targets the dedicated `flight_briefing_test` database via `DB_TEST_OWNER_URL` and `DB_TEST_APP_URL` (exported as `DB_OWNER_URL` and `DB_APP_URL` to `go test`); tests refuse to run against any database whose name does not end in `_test`. PostgreSQL tests fail when the database of these URLs is unreachable, and skip only when the URLs are unset. In CI (`CI=true`), unset URLs and an unreachable Dex fail too.

`internal/weather/testdata/mivek_golden.json` stores cross-check output generated offline from `metar-taf-parser-mivek` 1.13.1 (pinned in `scripts/requirements-mivek.txt`) for Go parser parity tests. To regenerate it after updating `internal/weather/testdata/mivek_fixtures.json`, run `scripts/generate_mivek_golden.py` inside a local Python virtual environment; Python is dev-only and never used at runtime or in CI.

`make help` lists all targets. [Conform](https://github.com/siderolabs/conform) checks commit messages in the `commit-msg` hook and on pull requests.

`make scan` and the `Trivy` job run [Trivy](https://trivy.dev): they report known vulnerabilities of every severity and fail on a high or critical one that has a fix, on a license missing from the allow list in `trivy.yaml` and on a third-party component without a license in the CycloneDX SBOM. `make scan` writes the SBOM to `bin/`, the job uploads it as a workflow artifact. The license check needs `jq`. The `Container Build` job builds the image with Buildx, scans it with Trivy under the same vulnerability rule, with every finding in the uploaded SARIF, and smoke-tests `migrate`, `seed` (with `deploy/dev/seed-fixture.yaml`) and `serve` against PostgreSQL 19 across `/api/health`, `/api/me` returning 401, `/healthz`, `/readyz`, `/status` and `/metrics`.

## Releases

[release-please](https://github.com/googleapis/release-please) keeps a release pull request against `main`; merging it tags the release and updates `CHANGELOG.md`. No container images are published and nothing is deployed.
