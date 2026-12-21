# Operations

This runbook covers production PostgreSQL roles, environment variables, timeouts, network exposure, gateway expectations and deployment order for `flight-briefing-backend`.

## PostgreSQL Roles and Grants

Production uses two dedicated non-superuser PostgreSQL 19 roles, matching the structure in `deploy/dev/postgres-init.sql` (with strong passwords and TLS enabled in production):

- `flight_briefing_owner`: owns the application database and holds `CREATE` on `public` (`NOSUPERUSER NOCREATEDB NOCREATEROLE`). Used exclusively by the `migrate` and `seed` subcommands via `DB_OWNER_URL`.
- `flight_briefing_app`: least-privilege runtime role (`NOSUPERUSER NOCREATEDB NOCREATEROLE`). Used exclusively by `serve` via `DB_APP_URL`.

The initial schema migration fails if `flight_briefing_app` does not already exist, and grants it:

- `USAGE` on `public` and `SELECT` on `public.goose_db_version` (for `/readyz`)
- Read-only `SELECT` on `reference.*`
- Scoped DML on `app.*` with column-level `UPDATE` on `app.app_user`, `app.session`, `app.aircraft_type_revision` and `app.registration_revision`
- No DDL privileges and no `UPDATE` privilege on the five immutable snapshot tables

## Ports and Network Exposure

| Port | Flag / Env | Endpoints | Exposure |
| --- | --- | --- | --- |
| `:8080` | `--api-address` / `API_ADDRESS` | `/api/health`, `/api/auth/*`, authenticated `/api/*` | Behind the gateway only |
| `:9090` | `--internal-address` / `INTERNAL_ADDRESS` | `/healthz`, `/readyz`, `/status`, `/metrics` | Cluster-internal only; **never expose externally** |

Keep `:9090` unreachable from outside the cluster. Kubernetes liveness probes target `/healthz`, readiness probes target `/readyz` and Prometheus scrapes `/metrics`.

## Environment Variable Checklist

Flags override environment variables; an empty or whitespace-only variable counts as unset.

| Variable | Subcommand | Required | Default | Production guidance |
| --- | --- | --- | --- | --- |
| `LOG_LEVEL` | all | no | `info` | Minimum structured log level (`debug`, `info`, `warn`, `error`); keep `info` in production (routine `< 500` API request logs emit at `debug`) |
| `DB_OWNER_URL` | `migrate`, `seed` | yes | none | `flight_briefing_owner` connection URI with TLS enabled; never pass to `serve` |
| `DB_APP_URL` | `serve` | yes | none | `flight_briefing_app` connection URI with TLS enabled |
| `SEED_FILE` | `seed` | yes (or `--file`) | none | Path to the mounted external reference seed YAML file |
| `SEED_ALLOW_OLDER` | `seed` | no | `false` | Leave `false`; enable only for intentional rollbacks |
| `COOKIE_SECURE` | `serve` | no | `true` | Keep `true` in production so session cookies require HTTPS |
| `OIDC_ISSUER_URL` | `serve` | yes | none | HTTPS OIDC issuer URL (discovered lazily on first login) |
| `OIDC_CLIENT_ID` | `serve` | yes | none | OIDC client identifier |
| `OIDC_CLIENT_SECRET` | `serve` | yes | none | OIDC client secret from a secret store |
| `OIDC_REDIRECT_URL` | `serve` | yes | none | Public HTTPS callback URL ending in `/api/auth/callback` |
| `OIDC_ALLOWED_SUBS` | `serve` | yes | none | Comma-separated allowed OIDC `sub` values; **an empty list denies all logins and active sessions** |
| `AWC_TIMEOUT` | `serve` | no | `10s` | Per-request NOAA AWC HTTP timeout; must satisfy `fetchDeadline (40s) >= AWC_TIMEOUT * 2 + 250ms` (max `19875ms`, `19s` whole seconds) |
| `AWC_BASE_URL` | `serve` | no | `https://aviationweather.gov` | Override only for controlled staging or mirrors |
| `AWC_METAR_CACHE_TTL` | `serve` | no | `5m` | In-memory METAR cache TTL |
| `AWC_TAF_CACHE_TTL` | `serve` | no | `10m` | In-memory TAF cache TTL |
| `AWC_REFRESH_COOLDOWN` | `serve` | no | `15s` | Minimum interval before manual refresh bypasses cached station data |
| `AWC_MAX_CONCURRENCY` | `serve` | no | `8` | Global outbound NOAA AWC concurrency cap |
| `SESSION_SLIDING_TTL` | `serve` | no | `720h` | Sliding session lifetime |
| `SESSION_MAX_TTL` | `serve` | no | `2160h` | Hard maximum session lifetime |
| `AUTH_RATE_LIMIT` | `serve` | no | `20` | Requests per minute per client IP on `/api/auth/*` |

## Timeouts and Graceful Shutdown

Timeout budgets layer from outbound upstream calls up to the edge gateway so no outer layer cuts an active briefing short:

| Layer | Budget | Notes |
| --- | --- | --- |
| Outbound weather fetch deadline | `40 s` | Caps total upstream METAR/TAF wait per flight create or refresh |
| HTTP server write timeout | `60 s` | Exceeds the `40 s` fetch deadline with headroom for evaluation and persistence |
| Graceful shutdown timeout | `65 s` | Exceeds the `60 s` write timeout so in-flight requests drain cleanly on `SIGINT` or `SIGTERM` |
| Pod `terminationGracePeriodSeconds` | `>= 70 s` | Must exceed the `65 s` graceful shutdown timeout before Kubernetes sends `SIGKILL` |
| Frontend create/refresh timeout | `65 s` | Matches server response completion without aborting valid slow briefings |
| Gateway/proxy read and write timeout | `>= 65 s` | Minimum upstream proxy timeout so the gateway does not cut a `60 s` backend response early |

## Gateway Contract

The frontend and backend share one public HTTPS origin behind the ingress or gateway:

- **Path routing:** route `/api` (including `/api/auth/*`) to backend `:8080`; route all other paths to the frontend.
- **TLS termination:** terminate TLS at the gateway and keep `COOKIE_SECURE=true` on `serve`.
- **Forwarded client IP:** forward `X-Forwarded-For` from trusted private, link-local or loopback proxy addresses only. Echo ignores `X-Forwarded-For` from untrusted peers when enforcing per-IP `/api/auth/*` rate limits.
- **Upstream timeouts:** configure upstream read and write timeouts to at least `65 s` so `60 s` backend responses are not truncated by the gateway.

## Deployment Order

Every rollout executes the three subcommands from the same container image in order:

1. **`migrate` (init container):** run `flight-briefing-backend migrate` with `DB_OWNER_URL`. `goose`'s PostgreSQL session locker serializes concurrent init containers safely. Migrations stay expand-and-contract compatible with the previous pod version.
2. **`seed` (job or post-migrate step):** mount the operator-supplied reference seed YAML file (no seed file is baked into the image) and run `flight-briefing-backend seed --file <path>` with `DB_OWNER_URL`.
3. **`serve` (application container):** run `flight-briefing-backend serve` with `DB_APP_URL`. `/readyz` returns `503` while the database schema version is older than the binary's embedded migrations and `200` once current (a newer schema version is accepted). Before the first seed loads, `/readyz` returns `200` while `/status` reports `missing`.

## Reference Seed Rollback

To roll back to a reference seed edition with an earlier `edition_valid_from` date, pass `--allow-older` (or `SEED_ALLOW_OLDER=true`) to `flight-briefing-backend seed --file <path>`. See [Seed Immutability and Rollback](maintenance.md#seed-immutability-and-rollback) for cited-edition immutability, canonical hashing, `edition_valid_to` updates, `-r2` fixes and rollback rules.
