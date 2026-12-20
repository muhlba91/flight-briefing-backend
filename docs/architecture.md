# Architecture

The backend is one Go binary with three commands: `migrate` applies embedded PostgreSQL SQL migrations and exits, `seed` loads a reference seed YAML file and exits, and `serve` runs the public API and internal ports.

## Overview

Solid lines exist today; dashed lines are planned.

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
        jobs["Background jobs"]
    end

    db[("PostgreSQL 19")]

    pilot -->|loads the app| web
    pilot -->|/api| api
    prom -->|scrapes| internal
    pilot -->|logs in| idp
    api -->|lazy OIDC discovery and token exchange| idp
    api -->|pgxpool and sqlc| db
    jobs -.-> db
    jobs -.-> sources
```

In local development the frontend's dev and preview servers forward `/api` to the backend.

## Ports

| Listener | Default | Paths | Exposure |
| --- | --- | --- | --- |
| API | `:8080` | `/api/health`, `/api/auth/*`, authenticated `/api/*` | public |
| Internal | `:9090` | `/healthz`, `/readyz`, `/status`, `/metrics` | never public |

Health probes, readiness checks, seed status and metric scrapes stay on the internal port, so exposing the API does not expose them.

## Packages

```mermaid
flowchart TD
    main["cmd/flight-briefing-backend"] --> configuration["internal/configuration"]
    main --> logging["internal/logging"]
    main --> db["internal/db"]
    main --> auth["internal/auth"]
    main --> api["internal/api"]
    main --> transport["internal/transport"]
    transport --> api
    transport --> auth
    transport --> logging
    api --> auth
    api --> db
    api --> profiles["internal/profiles"]
    api --> logging
    auth --> db
    auth --> profiles
    auth --> logging
    contract["api/openapi.yaml"] -.->|make generate| api
    queries["internal/db/queries/*.sql"] -.->|make generate| db
```

- `cmd/flight-briefing-backend`: entry point, subcommands (`serve`, `migrate`, `seed`), pool and signal handling
- `internal/configuration`: command line and environment variables, parsed by [kong](https://github.com/alecthomas/kong)
- `internal/logging`: JSON logger and structured log keys
- `internal/db`: PostgreSQL pool, transaction helper, embedded `goose` migrations, reference seed loader and `sqlc` queries
- `internal/auth`: generic OIDC PKCE login with lazy discovery, server-side sessions, CSRF protection, per-IP auth rate limiting and auth metrics
- `internal/profiles`: YAML and JSON import parser, plausibility and raise-only validation, canonical hashing and revision diffing
- `internal/api`: server code generated from `api/openapi.yaml` and its handlers
- `internal/transport`: [Echo](https://echo.labstack.com) servers, middleware, error handler, internal `/status` and graceful shutdown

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
    flight }o--o| route : "route_id"
    flight }o--o| registration : "registration_id"
    flight ||--o{ briefing_snapshot : "flight_id"
    briefing_snapshot ||--o{ snapshot_input : "snapshot_id"
    briefing_snapshot ||--o{ snapshot_reference : "snapshot_id"
    briefing_snapshot ||--o{ finding : "snapshot_id"
    briefing_snapshot ||--o{ not_checked_item : "snapshot_id"
```

## Database, Migrations and Immutability

- Deployments run `flight-briefing-backend migrate` as an init container from the same image as `serve`, connecting under the non-superuser owner role (`flight_briefing_owner`) with `goose`'s PostgreSQL session locker so concurrent runs serialize safely. The initial schema migration fails loudly if `flight_briefing_app` does not exist.
- Reference aerodrome, runway, weather station and default station-pin data is loaded separately through `flight-briefing-backend seed --file <path>` under `DB_OWNER_URL` after `migrate`. The container image contains no seed file; operators mount a seed YAML file at runtime and pass `--allow-older` only for intentional rollbacks to an earlier `edition_valid_from` date. `deploy/dev/seed-fixture.yaml` shows the expected format (`source`, `origin`, `airac_edition`, `edition_valid_from`, `edition_valid_to` and non-empty `aerodromes` with `lat`/`lon`/`elevation_ft`, `runways`, `stations` with `lat`/`lon`/`elevation_ft` and `station_pins`). The loader acquires a PostgreSQL transaction advisory lock, refuses unknown keys, YAML aliases, non-finite or out-of-range values, invalid enums or runway designators and older editions without `--allow-older`, upserts the edition idempotently (supporting validity extensions and new editions while preserving prior `reference_version` rows), updates `reference.source_manifest` and backfills default station pins for users who have none yet. Before any seed is loaded, `/readyz` returns 200 and `/status` reports `missing`.
- `serve` connects as `flight_briefing_app` with least-privilege grants: no DDL rights, `USAGE` on `public` with `SELECT` on `public.goose_db_version`, read-only access to `reference.*`, column-level `UPDATE` on `app.app_user (email, last_login_at)` and `app.session (last_seen_at, expires_at, revoked_at)`, `SELECT, INSERT` only on append-only history tables (`app.import`, `app.pilot_profile_revision`, `app.personal_minima_revision`), `SELECT, INSERT, UPDATE (status, confirmed_at)` only on `app.aircraft_type_revision` and `app.registration_revision`, and no `UPDATE` privilege on the five snapshot tables.
- `/readyz` queries `public.goose_db_version` as `flight_briefing_app` and returns 503 while the applied schema version is older than the migrations embedded in the binary. A newer schema version is accepted, so migrations must remain backward-compatible with the previous application version (expand and contract) across rolling upgrades.
- Database `BEFORE UPDATE` and `BEFORE DELETE` triggers on `app.briefing_snapshot`, `app.snapshot_input`, `app.snapshot_reference`, `app.finding` and `app.not_checked_item` block in-place updates and require a transaction-local `app.delete_reason` setting (`retention` or `flight_delete`) before any snapshot deletion.
- `app.aircraft_type` and `app.registration` carry `deleted_at` with partial unique indexes on active rows (`WHERE deleted_at IS NULL`): unused entries hard-delete and cascade their revisions, while entries referenced by flights (or types with soft-deleted registrations) soft-delete so historical flights remain readable and the same code or registration can be recreated cleanly.

## Requests and Security

- [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) generates a strict server from `api/openapi.yaml`: handlers take and return typed values.
- Each API request gets an ID in `X-Request-Id`. A client value of up to 64 letters, digits, `.`, `_` or `-` is kept. Handlers read it from the request context with `logging.RequestID`.
- One `log/slog` JSON line per API request holds the ID, method, path, route, status, latency and error; the query string, cookies, tokens and personal data are never logged. The internal port logs failures only. A status of 500 or above is logged as an error.
- API error responses carry the HTTP status text only, except structured validation messages on 422 responses and blocking registration names on 409 aircraft type delete conflicts; a failed `/metrics` scrape answers with a fixed message, while the error and any panic stack go to the log.
- Request bodies are limited to 1 MiB at the Echo layer (2 MiB on `/api/imports` so a 1 MiB YAML or JSON document fits inside the JSON envelope), and profile import documents are capped at 1 MiB with YAML nesting depth and alias limits enforced.
- All matched routes on the API listener are protected by a default-deny auth middleware except the explicit public allow-list (`GET /api/health`, `GET /api/auth/login`, `GET /api/auth/callback`). Authenticated routes require a valid `fb_session` cookie backed by `app.session` (`revoked_at IS NULL`, sliding and hard expiration checks) and re-check `OIDC_ALLOWED_SUBS` on every request. Mutating calls (`POST`, `PUT`, `PATCH`, `DELETE`) also require a matching `X-CSRF-Token` header verified in constant time. `/api/auth/*` and `/api/me` set `Cache-Control: no-store`, and the API listener sets `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` and `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'` on responses. Echo trusts `X-Forwarded-For` only from loopback, link-local and private networks and applies its built-in per-IP rate limiter on `/api/auth/*`.
- Revisioned profile and aircraft updates require `base_rev_no` optimistic locking (409 on stale revision); aircraft confirmation targets named revisions at `POST /api/aircraft/types/{id}/revisions/{rev}/confirm` and `POST /api/aircraft/registrations/{id}/revisions/{rev}/confirm` (409 if not the latest revision); deleting an unused aircraft type or registration removes its row and cascades revisions, while deleting one referenced by flights sets `deleted_at` and keeps revisions.
- Every user-owned query filters by `user_id` from the authenticated session; accessing another user's resource returns 404.
- [Prometheus](https://prometheus.io) metrics exported on `:9090/metrics`:
  - `http_requests_total`: API HTTP requests by `method`, `route` and `status`
  - `http_request_duration_seconds`: API request latency histogram by `method` and `route`
  - `auth_oidc_events_total`: OIDC flow events by `event` (`login_started`, `callback_ok`, `callback_failed`, `discovery_failed`, `sub_forbidden`, `logout_ok`)
  - `auth_session_rejections_total`: rejected session checks by `reason` (`missing`, `invalid`, `sub_not_allowed`)
  - `auth_csrf_rejections_total`: mutating requests rejected for missing or mismatched CSRF tokens
  - `auth_rate_limit_rejections_total`: `/api/auth/*` requests rejected by the per-IP rate limiter
  - Standard Go runtime and process collectors

On SIGINT or SIGTERM both servers stop accepting connections and wait up to 10 s for running requests.
