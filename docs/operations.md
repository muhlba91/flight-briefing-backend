# Operations

This runbook covers production PostgreSQL roles, environment variables, the connection pool, timeouts, network exposure, briefing job metrics and alerts, gateway expectations and deployment order for `flight-briefing-backend`.

## PostgreSQL Roles and Grants

Production uses two dedicated non-superuser PostgreSQL 19 roles, matching the structure in `deploy/dev/postgres-init.sql` (with strong passwords and TLS enabled in production):

- `flight_briefing_owner`: owns the application database and holds `CREATE` on `public` (`NOSUPERUSER NOCREATEDB NOCREATEROLE`). Used exclusively by the `migrate` and `seed` subcommands via `DB_OWNER_URL`.
- `flight_briefing_app`: least-privilege runtime role (`NOSUPERUSER NOCREATEDB NOCREATEROLE`). Used exclusively by `serve` via `DB_APP_URL`.

The initial schema migration fails if `flight_briefing_app` does not already exist. The migrations grant it:

- `USAGE` on `public` and `SELECT` on `public.goose_db_version` (for `/readyz`)
- Read-only `SELECT` on `reference.*` and `app.effective_station_pin`
- Scoped DML on `app.*` with column-level `UPDATE` on `app.app_user`, `app.session`, `app.aircraft_type_revision`, `app.registration_revision`, `app.briefing_job` and `app.flight_briefing_sequence`, and `DELETE` on `app.session` for the cleanup of expired sessions
- No DDL privileges, no `UPDATE` privilege on the five immutable snapshot tables, no `DELETE` on the four which belong to `app.briefing_snapshot` and no `UPDATE` or `DELETE` on `app.route_waypoint`

## Ports and Network Exposure

| Port | Flag / Env | Endpoints | Exposure |
| --- | --- | --- | --- |
| `:8080` | `--api-address` / `API_ADDRESS` | `/api/health`, `/api/about`, `/api/auth/*`, authenticated `/api/*` | Behind the gateway only |
| `:9090` | `--internal-address` / `INTERNAL_ADDRESS` | `/healthz`, `/readyz`, `/status`, `/metrics` | Cluster-internal only; **never expose externally** |

Keep `:9090` unreachable from outside the cluster. Kubernetes liveness probes target `/healthz`, readiness probes target `/readyz` and Prometheus scrapes `/metrics`.

## Environment Variable Checklist

Flags override environment variables; an empty or whitespace-only variable counts as unset.

| Variable | Subcommand | Required | Default | Production guidance |
| --- | --- | --- | --- | --- |
| `LOG_LEVEL` | all | no | `info` | Minimum structured log level (`debug`, `info`, `warn`, `error`); keep `info` in production (routine `< 500` API request logs emit at `debug`) |
| `DB_OWNER_URL` | `migrate`, `seed` | yes | none | `flight_briefing_owner` connection URI with TLS enabled; never pass to `serve` |
| `DB_APP_URL` | `serve` | yes | none | `flight_briefing_app` connection URI with TLS enabled and `pool_max_conns` set, see [Connection Pool](#connection-pool) |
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
| `AWC_METAR_CACHE_MARGIN` | `serve` | no | `1m` | Added to the time the next METAR is due; `0s` or more |
| `AWC_METAR_CACHE_MAX` | `serve` | no | `20m` | Longest time a METAR is cached; at least `AWC_CACHE_RECHECK` |
| `AWC_METAR_DEFAULT_INTERVAL` | `serve` | no | `30m` | METAR interval of a station without a known one |
| `AWC_TAF_CACHE_TTL` | `serve` | no | `40m` | Longest time a TAF is cached; at least `AWC_CACHE_RECHECK` |
| `AWC_CACHE_RECHECK` | `serve` | no | `1m` | Shortest time a weather answer is cached, and the whole time for a `SPECI`, an answer without a usable current report, a TAF whose dates cannot be confirmed or whose successor is overdue, or an answer with a skipped report (unreadable, from the future, a TAF without an issue time, or a further one with the same time) |
| `AWC_MAX_CONCURRENCY` | `serve` | no | `8` | Global outbound NOAA AWC concurrency cap |
| `AWC_REQUESTS_PER_MINUTE` | `serve` | no | `60` | NOAA AWC requests per minute and process, retries included; positive, and together with `AWC_REQUEST_BURST` at most 100 |
| `AWC_REQUEST_BURST` | `serve` | no | `40` | Requests which may be sent at once; positive, and together with `AWC_REQUESTS_PER_MINUTE` at most 100 |
| `BRIEFING_MAX_STATIONS` | `serve` | no | `20` | Weather stations a briefing uses at most, each counted once; at least 3. With a low value, a station added for a missing METAR or TAF is the first one left out |
| `SESSION_SLIDING_TTL` | `serve` | no | `720h` | Sliding session lifetime; positive and at most `SESSION_MAX_TTL` |
| `SESSION_MAX_TTL` | `serve` | no | `2160h` | Hard maximum session lifetime; positive |
| `AUTH_RATE_LIMIT` | `serve` | no | `20` | Requests per minute per client on `/api/auth/*`, a client being one IPv4 address or one IPv6 `/64` network; positive |
| `OPERATOR_TEXT` | `serve` | no | none | Plain text about the operator, at most 4000 characters, else the start fails. `GET /api/about` answers it to anyone without a session, so put nothing private in it |
| `TRUSTED_PROXIES` | `serve` | behind a proxy | loopback | Comma-separated CIDRs of the proxies whose `X-Forwarded-For` names the client, see [Gateway Contract](#gateway-contract) |
| `JOB_WORKERS` | `serve` | no | `2` | Briefing jobs run at the same time per instance |
| `JOB_POLL_INTERVAL` | `serve` | no | `1s` | Wait before an idle worker looks for a queued job again |
| `JOB_LEASE_TTL` | `serve` | no | `90s` | Lease of a claimed job; must exceed `JOB_RENEW_INTERVAL` + `10s` (final transaction timeout) |
| `JOB_RENEW_INTERVAL` | `serve` | no | `20s` | Time between lease renewals of a running job |
| `JOB_SWEEP_INTERVAL` | `serve` | no | `15s` | Time between sweeps of stale and old jobs and expired sessions, and queue measurements, the first at start; must be shorter than `JOB_LEASE_TTL` |
| `JOB_MAX_ATTEMPTS` | `serve` | no | `3` | Attempts after which a job fails |
| `JOB_MAX_AGE` | `serve` | no | `6m` | Time from enqueue after which a job expires; must exceed `JOB_MAX_ATTEMPTS` * `40s` (fetch deadline) |
| `JOB_RETENTION` | `serve` | no | `168h` | Time a finished job is kept; the last failed or expired job of a flight stays until a later run succeeds, fails or expires, or the flight is changed |
| `JOB_REFRESH_COOLDOWN` | `serve` | no | `15s` | Time after a successful job of a flight before it can be refreshed again |
| `DEPARTURE_REFRESH_WINDOW` | `serve` | no | `2h` | Time before departure from which a departure or quick check rests on the current METAR ([`rules.md`](rules.md#metar-and-taf-evaluation)); more than 0 and at most `3h` |
| `JOB_MAX_QUEUED_PER_USER` | `serve` | no | `5` | Queued jobs one user may have |
| `JOB_MAX_QUEUED` | `serve` | no | `50` | Queued jobs of all users |

Every `JOB_*` value must be positive.

## Connection Pool

HTTP requests, briefing jobs and `/readyz` of an instance share one pool. Without `pool_max_conns` in `DB_APP_URL` it holds 4 connections, or one per CPU if there are more, so busy workers can delay requests and the readiness probe on a small pod.

Set `pool_max_conns` to at least `2 * JOB_WORKERS + 1` for the jobs (a run and its lease renewal per worker, and the sweeper) plus 5 for HTTP requests and the probe: `pool_max_conns=10` with the default of 2 workers. `serve` logs `database pool is smaller than the job workers need` at start below that size. Raise it together with `JOB_WORKERS`, and keep the sum of all instances below `max_connections` of PostgreSQL.

## Timeouts and Graceful Shutdown

Weather is fetched by briefing jobs, not inside HTTP requests. The budgets are:

| Layer | Budget | Notes |
| --- | --- | --- |
| Outbound weather fetch deadline | 40 s | Caps the METAR/TAF wait per station and job attempt, including the waits for a concurrency slot and the request limit, which end after 39 s; stations are fetched at the same time |
| HTTP server write timeout | 60 s | Limits writing a response; requests do not wait for weather |
| Database transaction | 10 s | `transaction_timeout` in PostgreSQL for every transaction and single statement of `serve` and `seed`, none for migrations. The process has the same limit for transactions of several statements and for the single statements of the worker. A request which runs into it answers 503, the login callback redirects with `login_unavailable`, and a session whose expiry cannot be extended stays valid until it; the log has `transaction limit exceeded`, or for a single statement the PostgreSQL error `25P04` |
| Lease renewal and loading of the inputs of a briefing job | 10 s | A renewal which gets no answer is tried again at the next `JOB_RENEW_INTERVAL` |
| Briefing job release | 10 s | On `SIGINT` or `SIGTERM` the worker stops claiming and releases its jobs before HTTP drains |
| Graceful shutdown timeout | 65 s | Exceeds the 60 s write timeout so in-flight requests drain cleanly after the release |
| Pod `terminationGracePeriodSeconds` | >= 80 s | Must exceed the 10 s release plus the 65 s drain before Kubernetes sends `SIGKILL` |
| Gateway/proxy read and write timeout | >= 65 s | Minimum upstream proxy timeout which covers the 60 s server write timeout |

A job which is not released, for example after `SIGKILL`, is taken over by a sweeper once its lease expires.

When the NOAA AWC request limit is reached, up to `AWC_MAX_CONCURRENCY` requests wait for it, measured by `weather_awc_rate_limit_wait_seconds`. All others wait for a slot, measured by `weather_awc_semaphore_wait_seconds`. For a request which is refused because its turn would come too late, `weather_awc_rate_limit_wait_seconds` has only the time it waited behind other requests.

When NOAA AWC answers with status 429, the instance sends it no request for the `Retry-After` time (at most 60 s, 5 s without a usable header), and briefings which need an uncached report list it as `could not be checked: the weather service asked to wait, refresh in a minute`. The start of a pause logs `weather requests paused` and a later 429 logs `pause of weather requests extended` once the end is at least 1 s later than last logged, both at `warn` with the length from then on in `pause` (nanoseconds). `weather_awc_pauses_total` counts both. The pause ends by itself; a restart also ends it, but invites the next 429. If it recurs, lower `AWC_REQUESTS_PER_MINUTE` and `AWC_REQUEST_BURST` and check whether other instances or clients use the same outbound address, as the limit holds per process.

## Briefing Job Metrics and Alerts

Metrics with labels have no series before their first use.

| Metric | Meaning |
| --- | --- |
| `briefing_job_queue_depth` | Queued jobs |
| `briefing_job_oldest_queued_age_seconds` | Age of the oldest queued job |
| `briefing_job_run_duration_seconds` | Run duration by `outcome` |
| `briefing_job_outcomes_total` | Runs and state changes by `outcome` and `failure_class` |
| `briefing_job_lease_reclaims_total` | Running jobs taken back after their lease expired |
| `briefing_job_attempts_total` | Claims by `attempt` number |

`outcome` is one of:

- `succeeded`: a snapshot was written
- `queued`: the job returned to the queue
- `failed`, `canceled`, `expired`: the job ended without a snapshot
- `discarded`: the run changed nothing, because it was canceled or stopped, no longer held the job, finished after the job expired, its flight was deleted or its result could not be confirmed

`failure_class` is empty or one of `aerodrome_not_found`, `inputs_changed`, `internal_error`, `lease_expired`, `weather_unavailable` and `worker_shutdown`.

`weather_unavailable` is a refresh during a weather outage which kept the briefing ([`rules.md`](rules.md#refresh-during-a-weather-outage)). It is not retried, and every such refresh counts as a failure.

Starting values for alerts:

- an oldest queued job older than 30 s
- more than 3 lease reclaims in 15 min
- more than 3 failures (`outcome="failed"` or `outcome="expired"`) in 15 min

The queue age counts from the first enqueue, so a requeued job includes its earlier attempts. Every instance measures the same queue every `JOB_SWEEP_INTERVAL`, so aggregate the queue gauges with `max`, not `sum`.

## Time Sync

Keep the clocks of the `serve` hosts in sync, for example with NTP: the age of weather reports, and with it the rating, is judged by the clock of the instance. A refresh during a weather outage also compares the fetch time of an empty answer with the one of a report in the briefing, which another instance may have written.

## Gateway Contract

The frontend and backend share one public HTTPS origin behind the ingress or gateway:

- **Path routing:** route `/api` (including `/api/auth/*`) to backend `:8080`; route all other paths to the frontend.
- **TLS termination:** terminate TLS at the gateway and keep `COOKIE_SECURE=true` on `serve`.
- **Forwarded client IP:** set `TRUSTED_PROXIES` to the own addresses of the proxies only, as narrow as possible; the list replaces the default, which is loopback only, and a malformed entry stops the start. `X-Forwarded-For` of other peers is ignored, so behind a proxy which is not named all users share one limit on `/api/auth/*`.
- **Upstream timeouts:** configure upstream read and write timeouts to at least 65 s so 60 s backend responses are not truncated by the gateway.
- **Request body size:** allow request bodies of at least 5 MiB on `POST /api/routes/preview` and on `POST /api/flights`, and of at least 2 MiB on `POST /api/imports`.

## Deployment Order

Every rollout executes the three subcommands from the same container image in order:

1. **`migrate` (init container):** run `flight-briefing-backend migrate` with `DB_OWNER_URL`. `goose`'s PostgreSQL session locker serializes concurrent init containers safely. Migrations stay expand-and-contract compatible with the previous pod version, except 0009 (see the warning on live default station pins).
2. **`seed` (job or post-migrate step):** mount the operator-supplied reference seed YAML file (no seed file is baked into the image) and run `flight-briefing-backend seed --file <path>` with `DB_OWNER_URL`. Only a file with `status: verified` loads; `seed --check` with the same arguments shows the changes first and writes nothing, see [`maintenance.md`](maintenance.md#checking-a-seed-file).
3. **`serve` (application container):** run `flight-briefing-backend serve` with `DB_APP_URL`. The server starts at once, and the briefing job worker waits for the schema of the binary's version. `/readyz` returns 503 while the database schema version is older than the binary's embedded migrations and 200 once current (a newer schema version is accepted). Before the first seed loads, `/readyz` returns 200 while `/status` reports `missing`.

> [!WARNING]
> Upgrade to route flights or to changes of flights: an older instance can delete a route flight without its route and files, and still returns a briefing which a change has hidden.
> Stop all instances of the older version before the new version starts serving.

> [!WARNING]
> Upgrade to named trusted proxies: all users of a gateway which is not on loopback share one limit on `/api/auth/*`.
> Name it in `TRUSTED_PROXIES` before the new version starts.

> [!WARNING]
> Upgrade to live default station pins: after `migrate`, an older instance rates without pins, and its logins and `seed` runs copy pins back, which then replace newer defaults.
> Stop all older instances before `migrate`.

After a rollback, run the older version's `seed` to give existing users pins. Once no older instance runs again, delete copied pins if an older instance ran after `migrate` or after a rollback: `migrate` does not delete them a second time. This statement, run as the owner, removes all stored pins, so that the live defaults apply. Then tell the affected users to refresh flights which were briefed with copied pins or between the migration and this repair, as nothing marks them:

```sql
DELETE FROM app.station_pin;
```

## Reference Seed Rollback

To roll back to an older reference seed edition, one with an earlier `edition_valid_from` date, a lower revision of the same name or one which the current edition replaced, pass `--allow-older` (or `SEED_ALLOW_OLDER=true`) to `flight-briefing-backend seed --file <path>`. See [`maintenance.md`](maintenance.md#seed-immutability-and-rollback) for cited-edition immutability, canonical hashing, `edition_valid_to` updates, `-r2` fixes and rollback rules.
