# Architecture

The backend is one Go binary with three commands: `migrate` applies embedded PostgreSQL SQL migrations and exits, `seed` loads a reference seed YAML file (with `--check` it only shows what a load would change) and exits, and `serve` runs the public API and internal ports.

## Overview

```mermaid
flowchart LR
    pilot(["Pilot's browser"])
    web["Frontend (React app, served by Caddy)"]
    idp["Identity provider (OpenID Connect)"]
    sources["Weather and aviation data sources"]
    prom["Prometheus"]

    subgraph backend["Backend (one binary)"]
        api["API listener :8080"]
        internal["Internal listener :9090 (/healthz, /readyz, /status, /metrics)"]
        jobs["Briefing job worker"]
    end

    db[("PostgreSQL 19")]

    pilot -->|loads the app| web
    pilot -->|/api| api
    prom -->|scrapes| internal
    pilot -->|logs in| idp
    api -->|lazy OIDC discovery and token exchange| idp
    api -->|pgxpool and sqlc| db
    jobs --> db
    jobs -->|single-station METAR and TAF| sources
```

In local development the frontend's dev and preview servers forward `/api` to the backend. Creating, changing and refreshing a flight queue a [briefing job](#briefing-jobs) and answer before any weather is fetched, as [`adr/0009-asynchronous-briefing-execution.md`](adr/0009-asynchronous-briefing-execution.md), [`adr/0010-briefing-job-lifecycle-extensions-and-route-contracts.md`](adr/0010-briefing-job-lifecycle-extensions-and-route-contracts.md) and [`adr/0011-refresh-only-deduplication-and-server-side-refresh-failure.md`](adr/0011-refresh-only-deduplication-and-server-side-refresh-failure.md) decide.

## Ports

| Listener | Default | Paths | Exposure |
| --- | --- | --- | --- |
| API | `:8080` | `/api/health`, `/api/about`, `/api/auth/*`, authenticated `/api/*` | public, behind the gateway |
| Internal | `:9090` | `/healthz`, `/readyz`, `/status`, `/metrics` | never public |

Health probes, readiness checks, seed status and metric scrapes stay on the internal port, so exposing the API does not expose them.

## Packages

```mermaid
flowchart TD
    main["cmd/flight-briefing-backend"] --> configuration["internal/configuration"]
    main --> logging["internal/logging"]
    main --> db["internal/db"]
    main --> rules["internal/rules"]
    main --> weather["internal/weather"]
    main --> briefing["internal/briefing"]
    main --> auth["internal/auth"]
    main --> api["internal/api"]
    main --> transport["internal/transport"]
    configuration --> briefing
    configuration --> logging
    configuration --> weather
    transport --> api
    transport --> auth
    transport --> logging
    api --> auth
    api --> briefing
    api --> db
    api --> profiles["internal/profiles"]
    briefing --> skydemon["internal/skydemon"]
    briefing --> sources["internal/sources"]
    api --> logging
    briefing --> db
    briefing --> profiles
    briefing --> rules
    briefing --> weather
    briefing --> crosswind["internal/crosswind"]
    briefing --> daylight["internal/daylight"]
    briefing --> logging
    db --> profiles
    weather --> daylight
    weather --> logging
    profiles --> rules
    auth --> db
    auth --> profiles
    auth --> rules
    auth --> logging
    contract["api/openapi.yaml"] -.->|make generate| api
    queries["internal/db/queries/*.sql"] -.->|make generate| db
```

- `cmd/flight-briefing-backend`: entry point, subcommands (`serve`, `migrate`, `seed`), embedded rule validation at startup, pool, signal handling and shutdown order
- `internal/configuration`: command line and environment variables, parsed by [kong](https://github.com/alecthomas/kong)
- `internal/logging`: JSON logger and structured log keys
- `internal/db`: PostgreSQL pool, transaction helper, embedded `goose` migrations, reference seed loader and `sqlc` queries
- `internal/rules`: embedded `limits.yaml` thresholds, startup validator and canonical planned unchecked items
- `internal/daylight`: Meeus/NOAA solar ephemeris for BCMT, sunrise, sunset, ECET and daylight margin checks
- `internal/crosswind`: runway filtering, analytical worst-case wind sweeps, conservative rounding and tie-breaking
- `internal/sources`: the kinds of data source, the name and page of the weather source and the name of reference data without an attribution
- `internal/skydemon`: strict readers of the SkyDemon `.gpx` and `.flightplan` route files, which read only what a route needs
- `internal/weather`: NOAA AWC single-station HTTP client with a request rate limit, a pause of all requests after a 429 and a cache which follows the report schedule, strict METAR/TAF parsers, station selector with a station limit per briefing and TAF timeline evaluator
- `internal/briefing`: deterministic minima engine, quick-check and route flight orchestration, snapshot persistence, change-since-mark diffing, the route preview and the briefing job worker
- `internal/auth`: generic OIDC PKCE login with lazy discovery, server-side sessions, CSRF protection, auth rate limiting per client (IPv4 address or IPv6 `/64`) and auth metrics
- `internal/profiles`: YAML and JSON import parser, plausibility and raise-only validation, canonical hashing and revision diffing
- `internal/api`: server code generated from `api/openapi.yaml` and its handlers
- `internal/transport`: [Echo](https://echo.labstack.com) servers, middleware, error handler, internal `/status` and graceful shutdown

## Route Preview

`POST /api/routes/preview` takes the content of a SkyDemon `.gpx` file and optionally of the `.flightplan` file of the same route as JSON text, as `adr/0010-briefing-job-lifecycle-extensions-and-route-contracts.md` and [`adr/0023-the-gpx-file-carries-the-route.md`](adr/0023-the-gpx-file-carries-the-route.md) decide, and returns the route with its distances and still air times. It stores nothing and fetches nothing: the files are parsed, and the reference aerodromes and the user's aircraft are read in one read-only transaction. [`rules.md`](rules.md#route-preview) specifies the values.

## Route Flights

`POST /api/flights` takes the same files and parses them with the same code. It writes `app.route`, with the files as uploaded, its `app.route_waypoint` rows, the flight and its first job in one transaction, and deleting the flight deletes the route. `source_file` holds the `.gpx` file when it is the only one (`source_format` `gpx`), else the `.flightplan` file with the `.gpx` file in `gpx_file`. `plan_meta` keeps the codes, the name of the alternate, the legs with a typed altitude and the alternate of the files, so the files are not read again. Briefings and flight detail compute distances and times from the stored points. [`rules.md`](rules.md#route-briefing) specifies the rating.

## Data Model

PostgreSQL separates shared aeronautical data in `reference` from user-scoped state and immutable snapshots in `app`.

```mermaid
erDiagram
    source_manifest }o--o| reference_version : "current_version_id"
    reference_version ||--o{ aerodrome : "version_id"
    aerodrome ||--o{ runway : "aerodrome_id"
    reference_version ||--o{ station : "version_id"
    reference_version ||--o{ default_station_pin : "version_id"

    app_user ||--o{ session : "user_id"
    app_user ||--|| settings : "user_id"
    app_user ||--o{ station_pin : "user_id"
    app_user ||--o{ import : "user_id"
    app_user ||--o{ pilot_profile_revision : "user_id"
    app_user ||--o{ personal_minima_revision : "user_id"
    app_user ||--o{ aircraft_type : "user_id"
    aircraft_type ||--o{ aircraft_type_revision : "type_id"
    app_user ||--o{ registration : "user_id"
    aircraft_type ||--o{ registration : "type_id"
    registration ||--o{ registration_revision : "registration_id"
    settings }o--o| registration : "preferred_registration_id"
    app_user ||--o{ route : "user_id"
    route ||--o{ route_waypoint : "route_id"
    app_user ||--o{ flight : "user_id"
    flight |o--o| route : "route_id"
    flight }o--o| registration : "registration_id"
    flight ||--o{ briefing_snapshot : "flight_id"
    briefing_snapshot ||--o{ snapshot_input : "snapshot_id"
    briefing_snapshot ||--o{ snapshot_reference : "snapshot_id"
    briefing_snapshot ||--o{ finding : "snapshot_id"
    briefing_snapshot ||--o{ not_checked_item : "snapshot_id"
    app_user ||--o{ briefing_job : "user_id"
    flight ||--o{ briefing_job : "flight_id"
    flight ||--o| flight_briefing_sequence : "flight_id"
    briefing_job }o--o| briefing_snapshot : "snapshot_id"
```

## Briefing Jobs

`serve` runs a worker for briefing jobs, the only way a briefing is evaluated; it starts once the database schema is ready. Each job is one row in `app.briefing_job`, which it keeps across attempts.

A run fetches the METAR and the TAF of each station. Where the newest TAF is not valid yet and a window of the flight starts before it, a second request within the same fetch deadline asks for the TAF valid now, and both TAFs rate, see [`rules.md`](rules.md#replaced-taf).

```mermaid
stateDiagram-v2
    [*] --> queued: enqueue
    queued --> running: claim, attempt + 1
    running --> succeeded: snapshot written
    running --> queued: lease lost, inputs changed, shutdown, panic or database error, attempts left
    running --> failed: no attempts left or permanent error
    queued --> canceled: cancel
    running --> canceled: cancel
    queued --> canceled: flight changed
    running --> canceled: flight changed
    queued --> expired: expires_at passed
    running --> expired: expires_at passed
```

- `POST /api/flights` validates the inputs without fetching weather, then writes the flight and its job in one transaction. It and `POST /api/flights/{id}/refresh` answer 202 with the flight and its job.
- A `PATCH /api/flights/{id}` which changes the departure time, the aircraft, the alternate or the cruise settings locks the flight and, in one transaction, checks and saves the values, sets `version_floor`, removes the mark, ends the active job as `canceled` with `superseded` (or `expired` when overdue), checks the queue limits and queues a job with the trigger `edit`. A full queue answers 503 with `Retry-After` and changes nothing ([`adr/0016-a-changed-flight-hides-its-earlier-briefings.md`](adr/0016-a-changed-flight-hides-its-earlier-briefings.md)). The latest snapshot of list, detail, status and mark is the newest one above `version_floor`. List, detail, status and run list return `version_floor`, so that a client recognizes a briefing which it still holds from before a change. A refresh which replaces a lost cruise setting sets `version_floor` and removes the mark as well.
- A refresh without an active job answers 429 during the `JOB_REFRESH_COOLDOWN` after a successful job of the flight, and 503 when `JOB_MAX_QUEUED_PER_USER` or `JOB_MAX_QUEUED` queued jobs are reached, both with `Retry-After`. A full queue also rejects a create, which then writes nothing. Without reference data, a create, a refresh and a change of the departure time, aircraft, alternate or cruise settings answer 503 `reference_data_missing` without `Retry-After`. Simultaneous requests can pass a limit by one each.
- Clients poll `GET /api/flights/{id}/briefing-status`, whose `ETag` is the flight's briefing sequence, and cancel with `POST /api/flights/{id}/briefing-jobs/{job_id}/cancel`, which leaves an ended job unchanged and expires an overdue one, so that a cancel cannot hide a failed refresh. Jobs, status and progress carry no rating and no weather text. `refresh_failed` stays true after a failed or expired refresh until a run succeeds or the flight changes, and `refresh_failure` holds the time and error code of that run, also for a client which reloads. The app keeps the `green` of the briefing until its end after a failed refresh which the server confirms or the activity list reports first. List, detail and status carry the sequence as `briefing_sequence`, by which a client drops an answer that arrives late.
- List and detail also carry `changed_profiles`, computed on every read from `app.snapshot_reference` of the latest snapshot, the current revisions and the current seed, for `cruise_settings` also from the recorded and the current settings ([`adr/0014-flight-answers-report-changed-profiles.md`](adr/0014-flight-answers-report-changed-profiles.md), [`adr/0018-changed-reference-data-counts-as-a-change.md`](adr/0018-changed-reference-data-counts-as-a-change.md), [`adr/0022-flights-keep-their-own-cruise-settings.md`](adr/0022-flights-keep-their-own-cruise-settings.md)). It can change without a new `briefing_sequence`, as can the name and the description.
- `earliest_stale_at` of a flight and `checked_in_time` of a flight and its snapshot are computed on read as well, from the findings, the evaluation time in `computed` and the departure time, see [`rules.md`](rules.md#staleness-and-reference-seed-validity). Neither adds a table or column.
- `GET /api/briefing-jobs` lists the jobs of the user across all flights, newest first, with attempt and retention time. It carries no rating, weather text or worker claim. It shows the flight as it is now, also for a run of earlier values.
- A flight has at most one `queued` or `running` job. A refresh returns that job, unless it is overdue: then it is expired, a run of it in this process is stopped and a new job is queued.
- PostgreSQL ends every transaction and single statement of `serve` and `seed` after 10 s (`transaction_timeout` of each pool connection), so that a paused or lost instance cannot keep a lock or commit late; migrations have no limit. A request which runs into the limit answers 503 without a code, and whether its change was saved is then unknown. [`operations.md`](operations.md) lists the other effects.
- A run claims a job with a lease, selects the stations up to `BRIEFING_MAX_STATIONS`, fetches each station on its own while renewing the lease and writes the snapshot in one final transaction. That transaction locks the flight and succeeds only while the run still holds the job and `expires_at` has not passed, so a canceled, superseded or expired run writes nothing.
- When the flight, the selected stations or the reference seed changed during the run, the job returns to `queued` while attempts remain, or expires when it is overdue, and fails once none are left. Unlike in ADR 9, stations are selected when a run starts, not when the job is queued. Minima, aircraft and settings are read in the final transaction.
- The job's progress holds its stage and the fetch state of each station. A progress write succeeds only while the run holds the job, and a failed one is logged and does not end the run.
- Missing or failed weather still writes a snapshot, which records what could not be checked. A run ending in an error writes none, and neither does a refresh which a weather outage leaves without anything new ([`rules.md`](rules.md#refresh-during-a-weather-outage), [`adr/0020-a-failed-refresh-keeps-a-green.md`](adr/0020-a-failed-refresh-keeps-a-green.md)). A run takes the report of a failed request from the shown briefing and marks the input `carried_over` in its `payload`. A report which is listed only because a held rating rests on it is marked `held` there ([`adr/0028-a-failed-station-keeps-its-last-report.md`](adr/0028-a-failed-station-keeps-its-last-report.md)).
- A sweeper returns jobs with a lost lease to `queued` or `failed`, expires overdue ones and deletes finished jobs after the retention time. The last failed or expired job of a flight stays until a later run ended with a result or the flight was changed. A successful job and the canceled one of a change stay until the failed or expired jobs before them are deleted, so that none of those counts as the last run again. The sweeper also deletes sessions past `expires_at`, which signing out sets to the current time.
- Lease, expiry and retention times are written and compared on the database clock.
- Locks are taken in one order: flight, job, sequence, then the shared seed advisory lock.
- `app.flight_briefing_sequence` counts per flight and rises with every job state change, progress write and snapshot insert, to mark changes for status polling.

## Database, Migrations and Immutability

- Deployments run `flight-briefing-backend migrate` as an init container from the same image as `serve`, connecting under the non-superuser owner role (`flight_briefing_owner`) with `goose`'s PostgreSQL session locker so concurrent runs serialize safely. The initial schema migration fails loudly if `flight_briefing_app` does not exist.
- Reference aerodrome, runway, weather station and default station-pin data is loaded separately through `flight-briefing-backend seed --file <path>` under `DB_OWNER_URL` after `migrate`. The container image contains no seed file; operators mount a seed YAML file at runtime (`deploy/dev/seed-fixture.yaml` shows the expected format), and the loader validates the file and updates `reference.source_manifest`. `seed --check` shows what a load would change and writes nothing, see [`maintenance.md`](maintenance.md#checking-a-seed-file). Cited-edition immutability, canonical hashing, in-place `edition_valid_to` updates, concurrency checks and `--allow-older` rollbacks are specified in [`maintenance.md`](maintenance.md#seed-immutability-and-rollback). Before any seed is loaded, `/readyz` returns 200 and `/status` reports `missing`.
- Migration 0002 allows null ratings on informational awareness notes (`kind = 'note'`, enforced by `chk_finding_kind_rating`). It also bounds flight ETD window offsets to 0 to 1440 minutes via `chk_flight_etd_window`, indexes `app.snapshot_reference (ref_id)` for cited-edition checks and indexes `app.flight (briefed_snapshot_id)` via `idx_flight_briefed_snapshot_id` for marked-snapshot lookups.
- Migration 0003 adds `app.briefing_job` and `app.flight_briefing_sequence`, both deleted with their flight.
- Migration 0004 indexes the job list, the newest job of a flight and the flight list by departure time, and requires an `error_code` on `failed` jobs and on no other.
- Migration 0005 adds `app.flight.description` and `app.finding.subject_role`, which is null in older snapshots, indexes the expiry of sessions and lets the app role delete them.
- Migration 0006 adds the position of the alternate (`app.flight.alternate_lat` and `alternate_lon`, only together), `app.flight.version_floor`, `app.snapshot_input.subject_role` and `app.not_checked_item.subject` and `subject_role`. All are null in older rows. Only a route flight can have an alternate (`chk_flight_alternate_route`), and a route belongs to one flight (`uq_flight_route_id`).
- Migration 0007 allows the reason `not_rated` in `app.not_checked_item` and indexes `app.settings (preferred_registration_id)`.
- Migration 0008 limits which rating, sub-type and excess a new finding can combine (`chk_finding_values`). It is added as `NOT VALID`, so older findings are not checked.
- Migration 0009 adds the view `app.effective_station_pin`, which holds per aerodrome the own pins of a user or else the defaults of the current version of an enabled seed, and deletes every row of `app.station_pin`, as all of them were copies of defaults.
- Migration 0010 allows the error code `weather_unavailable` in `app.briefing_job` and revokes from the app role what nothing uses: `DELETE` on the four tables of a snapshot's content and `UPDATE` and `DELETE` on `app.route_waypoint`.
- Migration 0011 adds `app.settings.official_briefing_url`, the own link of a user to the official briefing, which is null by default. The API stores only an `https://` address with a host, without user info, spaces or control characters, of at most 2048 bytes, and a `CHECK` constraint repeats the prefix and the length.
- Migration 0012 adds `reference.reference_version.attribution_name` and `attribution_url`, both or none (`chk_reference_version_attribution`). A briefing reads them from the edition it cites.
- Migration 0013 adds `app.registration.preferred_perf_options` and `app.flight.perf_options`, both null in older rows. A route flight without settings holds the JSON `null`, so that the SQL `NULL` marks a flight of an earlier version, which a refresh or an edit that queues a run gives settings. The `cruise_setting` which older rows hold in `app.route.plan_meta` is not read.
- Migration 0014 allows the station category `distant_pin` in `app.snapshot_input`, a pinned station outside the limits for a reference station.
- `serve` connects as `flight_briefing_app` with least-privilege grants: no DDL rights, `USAGE` on `public` with `SELECT` on `public.goose_db_version`, read-only access to `reference.*` and `app.effective_station_pin`, column-level `UPDATE` on `app.app_user (email, last_login_at)` and `app.session (last_seen_at, expires_at, revoked_at)`, `DELETE` on `app.session`, `SELECT, INSERT` only on append-only history tables (`app.import`, `app.pilot_profile_revision`, `app.personal_minima_revision`), `SELECT, INSERT, UPDATE (status, confirmed_at)` only on `app.aircraft_type_revision` and `app.registration_revision`, `SELECT, INSERT, DELETE, UPDATE (state, attempt, claimed_by, lease_until, progress, error_code, cancel_reason, snapshot_id, started_at, finished_at, retain_until)` on `app.briefing_job`, `SELECT, INSERT, UPDATE (seq)` on `app.flight_briefing_sequence`, `SELECT, INSERT, UPDATE` on `app.settings`, `SELECT, INSERT, UPDATE, DELETE` on station pins, aircraft types, registrations, routes and flights, `SELECT, INSERT` on route waypoints, `SELECT, INSERT, DELETE` on `app.briefing_snapshot` and `SELECT, INSERT` on its four content tables; rows without `DELETE` go with their flight or route by cascade.
- `/readyz` queries `public.goose_db_version` as `flight_briefing_app` and returns 503 while the applied schema version is older than the migrations embedded in the binary. A newer schema version is accepted, so migrations must remain backward-compatible with the previous application version (expand and contract) across rolling upgrades. Migration 0009 is the exception, see [`operations.md`](operations.md#deployment-order).
- Database `BEFORE UPDATE` and `BEFORE DELETE` triggers on `app.briefing_snapshot`, `app.snapshot_input`, `app.snapshot_reference`, `app.finding` and `app.not_checked_item` block in-place updates and require a transaction-local `app.delete_reason` setting (`retention` or `flight_delete`) before any snapshot deletion.
- `app.aircraft_type` and `app.registration` carry `deleted_at` with partial unique indexes on active rows (`WHERE deleted_at IS NULL`): unused entries hard-delete and cascade their revisions, while entries referenced by flights (or types with soft-deleted registrations) soft-delete so historical flights remain readable and the same code or registration can be recreated cleanly.

## Requests and Security

- [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) generates a strict server from `api/openapi.yaml`: handlers take and return typed values.
- Each API request gets an ID in `X-Request-Id`. A client value of up to 64 letters, digits, `.`, `_` or `-` is kept. Handlers read it from the request context with `logging.RequestID`, and each log line of a request holds it.
- One `log/slog` JSON line per API request holds the ID, method, path, route, status, latency and error; the query string, cookies and tokens are never logged. Other lines name the user ID (sign-in, a failed CSRF check, an account which is no longer allowed), the OIDC subject of a refused sign-in, the flight ID of a job which is stopped or fails or of a stored route which cannot be read, and the station of a report which cannot be fetched or read. The path can hold IDs. Email addresses, routes and briefings are not logged on purpose; an error message can contain details of the failed request. Statuses below 500 are logged at `DEBUG` so routine traffic stays quiet at the default `INFO` level (`LOG_LEVEL`), while statuses of 500 or above are logged at `ERROR`. The internal port logs failures only.
- API error responses carry the HTTP status text, and a `code` from the `ErrorCode` list of the contract on every 409 and where a client can act on another status. A 403 tells a rejected CSRF token from an account which is not allowed, a 404 names what is missing of the request body, or the aerodrome of a quick check to change, and a 408 is a body which came too slowly. A 429 is the cooldown or the rate limit, a 503 a full queue or missing reference data. A 404 for the resource of the path has no code. A 503 without a code is the transaction limit, which the login callback answers with `login_unavailable` instead, or comes from a gateway. A login which cannot start redirects to `/login?error=` with `login_unavailable` or `rate_limited`, a callback with `access_denied`, `account_not_allowed`, `invalid_state`, `auth_failed`, `login_unavailable` or `rate_limited`. Only validation messages on 422 responses and blocking registration names on 409 aircraft type delete conflicts are added; a failed `/metrics` scrape answers with a fixed message, while the error and any panic stack go to the log.
- Request bodies are limited to 1 MiB at the Echo layer (2 MiB on `POST /api/imports` so a 1 MiB YAML or JSON document fits inside the JSON envelope, and 5 MiB on `POST /api/routes/preview` and `POST /api/flights` for two route files of at most 2 MiB each), and profile import documents are capped at 1 MiB with YAML nesting depth and alias limits enforced.
- Centralized transport middleware rejects NUL bytes (raw, percent-encoded and JSON-escaped `\u0000` or `\U0000`) and invalid UTF-8 in URL paths, query strings and request bodies, and rejects unpaired JSON UTF-16 surrogates in request bodies, with HTTP 422 (`ValidationError` on standard routes and `ImportResponse` with `result: "rejected"` on `POST /api/imports`). URL and query are checked on every request, a body only where a route matches the path and method. Bodyless methods (`GET`, `HEAD`, `OPTIONS`) skip body inspection so malformed bodies do not break read endpoints or `GET /api/health`; unreadable or truncated bodies on body-bearing methods return HTTP 400, and bodies which do not arrive within the read timeout 408. `POST /api/imports` also rejects YAML `!!binary` tags and runs a recursive post-decode check on all decoded strings so NUL bytes or invalid UTF-8 cannot reach PostgreSQL. Upstream weather responses containing NUL bytes or invalid UTF-8 are rejected with no raw text kept, rather than returning HTTP 500. They count as a report which cannot be read, see [`rules.md`](rules.md#metar-and-taf-evaluation).
- All matched routes on the API listener are protected by a default-deny auth middleware except the explicit public allow-list (`GET /api/about`, `GET /api/health`, `GET /api/auth/login`, `GET /api/auth/callback`). `GET /api/about` reads no database and answers only the text of `OPERATOR_TEXT`. Authenticated routes require a valid `fb_session` cookie backed by `app.session` (`revoked_at IS NULL`, sliding and hard expiration checks) and re-check `OIDC_ALLOWED_SUBS` on every request. Mutating calls (`POST`, `PUT`, `PATCH`, `DELETE`) also require a matching `X-CSRF-Token` header verified in constant time. Responses below `/api` carry `Cache-Control: no-store`, except the briefing status with `private, no-cache`, and the API listener sets `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` and `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'` on responses. Echo trusts `X-Forwarded-For` only from the proxies of `TRUSTED_PROXIES`, by default loopback, and applies its built-in rate limiter on `/api/auth/*` per IPv4 address or IPv6 `/64` network.
- Revisioned profile and aircraft updates require `base_rev_no` optimistic locking (409 on stale revision); aircraft confirmation targets named revisions at `POST /api/aircraft/types/{id}/revisions/{rev}/confirm` and `POST /api/aircraft/registrations/{id}/revisions/{rev}/confirm` (409 if not the latest revision) and locks the aircraft as an update does; aircraft and aerodrome reads of several queries run in one `REPEATABLE READ, READ ONLY` transaction, and an aircraft without a revision is never answered; deleting an unused aircraft type or registration removes its row and cascades revisions, while deleting one referenced by flights sets `deleted_at` and keeps revisions.
- Every user-owned query filters by `user_id` from the authenticated session; accessing another user's resource returns 404.
- [Prometheus](https://prometheus.io) metrics exported on `:9090/metrics`:
  - `http_requests_total`: API HTTP requests by `method`, `route` and `status`
  - `http_request_duration_seconds`: API request latency histogram by `method` and `route`
  - `auth_oidc_events_total`: OIDC flow events by `event` (`login_started`, `callback_ok`, `callback_failed`, `discovery_failed`, `sub_forbidden`, `logout_ok`)
  - `auth_session_rejections_total`: rejected session checks by `reason` (`missing`, `invalid`, `sub_not_allowed`)
  - `auth_csrf_rejections_total`: mutating requests rejected for missing or mismatched CSRF tokens
  - `auth_rate_limit_rejections_total`: `/api/auth/*` requests rejected by the rate limiter
  - `weather_awc_requests_total`: outbound NOAA AWC requests by `kind` (`metar` or `taf`) and `outcome`: `ok`, `empty` or `error`
  - `weather_awc_request_duration_seconds`: outbound NOAA AWC request latency histogram by `kind` and `outcome`
  - `weather_awc_cache_events_total`: weather cache lookups by `kind` and `event` (`hit`, `miss`, `cooldown`); `cooldown` is a remembered failure of the station, not the pause after a 429
  - `weather_awc_rate_limit_wait_seconds`: time in seconds a request with a concurrency slot spent waiting for the NOAA AWC rate limit
  - `weather_awc_semaphore_wait_seconds`: time in seconds spent waiting for a NOAA AWC concurrency slot, also while the slots wait for the rate limit
  - `weather_awc_pauses_total`: pauses of all NOAA AWC requests after a 429; a running pause counts again each time its end has moved by at least 1 s
  - `weather_parse_unknown_tokens_total`: unrecognized weather report tokens by `report_kind` (`METAR`, `SPECI`, `TAF`)
  - `briefing_job_*`: the job queue and its runs, listed in [`operations.md`](operations.md#briefing-job-metrics-and-alerts)
  - Standard Go runtime and process collectors

On SIGINT or SIGTERM the worker stops and releases its briefing jobs within 10 s, then both servers stop accepting connections and wait up to 65 s for running requests. See `operations.md` for production timeouts, roles and deployment order.
