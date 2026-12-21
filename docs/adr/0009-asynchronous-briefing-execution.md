# 9. Asynchronous Briefing Execution

Accepted, 2026-12-21

## Context

`POST /api/flights` and `POST /api/flights/{id}/refresh` currently fetch live weather synchronously inside the HTTP request handler. With one weather provider (NOAA AWC) and single-aerodrome quick checks, synchronous execution stays within a 40 s fetch deadline and 60 s server write timeout. Adding a second weather or aviation data source (such as NOTAM, winds aloft or multi-aerodrome routes) will make synchronous HTTP execution brittle against slow upstreams, reverse-proxy timeouts and client disconnects.

NOAA's Aviation Weather Center OpenAPI schema (`/data/schema/openapi.yaml`) documents `ids` as a comma-separated list of ICAO station IDs on `/api/data/metar` and `/api/data/taf`. With our own station cap of up to 8 stations per briefing, batching could collapse station lookups into 2 calls (1 METAR and 1 TAF). [ADR 7](0007-on-demand-weather-fetching-with-in-memory-cache.md) chose per-station requests because multi-station queries can drop stations under load; adopting batching later would amend ADR 7. Missing-station handling and maximum-length behaviour on batched queries are unmeasured, so batching stays a later optimisation and per-station attribution needs a test first so partial batch responses still preserve per-station cache hits and missing-source diagnostics. Even with batching, independent aviation sources have distinct latency profiles and need decoupled execution.

## Decision

Briefing execution moves to an asynchronous PostgreSQL-backed job model before a second weather or aviation data source lands. Clients poll a flight-scoped status endpoint with `ETag` first; server-sent events (SSE) remain gated until live updates warrant streaming, while the backend builds the SSE seams upfront. No sub-task table is introduced, and shared Valkey caching stays deferred until multi-replica coordination requires it.

### Job Model, Leases and Cooldowns

- **One row per run:** a PostgreSQL job table stores one row per briefing run, with an optional JSON progress column for UI status and no sub-task rows. A partial unique index on `flight_id` where state is `queued` or `running` guarantees at most one active job per flight. Double create or refresh requests use `INSERT ... ON CONFLICT` on that partial unique index, then re-select and return the existing active job with HTTP `202`.
- **Cross-pod cooldown:** the per-flight refresh cooldown is derived from the job table (the latest job for that flight), so it holds across pods without a shared cache. The client also disables the refresh button while a run is active. Valkey later replaces only the per-station weather cooldown (along with the weather cache and cross-pod weather in-flight lock).
- **In-process worker and PostgreSQL clock:** workers run inside `serve`, claim queued rows with `FOR UPDATE SKIP LOCKED` and record a lease via `claimed_by`, `lease_until` and `attempt`. All lease timestamps are written and compared using PostgreSQL `now()`, never the pod clock. Running workers renew leases periodically and a sweeper re-claims expired leases.
- **Configurable defaults and timing invariants:** all limits are configurable with these defaults:
  - Lease TTL: `90 s`
  - Renew interval: `20 s`
  - Sweeper interval: `15 s`
  - Max attempts: `3`
  - Max age: `360 s` (`6 min`)
  - Per-flight cooldown: `15 s`
  - Terminal job retention: `7 days`
  - Queue caps: `5` per user, `50` total
  Configuration must satisfy `lease TTL > renew interval + longest non-renewing step` and `max age > max attempts * fetch deadline` (`360 s > 3 * 40 s = 120 s`). The `360 s` default also exceeds worst-case dead-pod recovery across all attempts (`3 * (90 s lease TTL + 15 s sweeper) = 315 s`); if an operator configures a lower `max age`, `max age` can end a job before all `max attempts` run out.
- **Retry and cache reuse:** while a lease stays valid, the worker continues; after lease expiry another worker restarts the job and reuses weather observations still within their cache TTL (in-memory initially as in [ADR 7](0007-on-demand-weather-fetching-with-in-memory-cache.md), and later Valkey).
- **Re-enqueue updates the same row:** when station pins, the active reference seed or flight parameters change mid-job, re-enqueuing updates the same job row (`attempt = attempt + 1`, state `queued`), counts against `max_attempts` and never inserts a second active row.
- **Fenced finalization order:** finalization runs inside one PostgreSQL transaction in this exact order so lock acquisition matches `DeleteFlight` (`flight` row first, then `job` row) and avoids deadlocks:
  1. Lock the flight row (`FOR UPDATE`).
  2. Fenced job `UPDATE` (`WHERE claimed_by = $me AND attempt = $n`).
  3. Load personal minima, aircraft and user settings.
  4. Insert the immutable snapshot (following [ADR 5](0005-immutable-briefing-snapshots-and-cited-seeds.md)).
  If step 1 finds no flight row, step 2 updates `0` rows or the locked flight row no longer matches the job parameters, the entire transaction rolls back so a zombie or stale worker never writes a snapshot.

### Failure Classes, Create Flow, Rating Rule and Deletion

- **Two failure kinds:**
  - *Source failures* (upstream timeouts after in-attempt retries, HTTP errors, missing or unparseable reports) still write an immutable snapshot recording every item that could not be checked as `"could not be checked"` under `not_checked`.
  - *Infrastructure failures* (lease expiry once `max_attempts` is exhausted, database errors or exceeded `max_age`) write no snapshot and end the job as `failed`. On a flight with a prior snapshot, that snapshot remains latest and the UI triggers failed-refresh degradation; on a flight without a snapshot, the UI shows a terminal `"could not check, try again"` view, never `GREEN` or a provisional rating.
  - A reference seed change mid-job updates the job row to re-enqueue rather than marking it `failed`.
- **Synchronous validation on create:** `POST /api/flights` validates and loads inputs synchronously (rejecting ended departure windows with HTTP `422`, deleted registrations with HTTP `404`, unknown aerodromes and seed errors), inserts the flight and queued job in one transaction and returns HTTP `202`. The worker evaluates with a past departure window allowed (`PURPLE` `incomplete` plus `not_checked`, matching the refresh rule).
- **Rating rule and OpenAPI shape:** a snapshot is written only by a completed evaluation. `checking` is a read-model state, not a snapshot and not a rating (never `GREEN`, `AMBER`, `RED`, `PURPLE` or `UNKNOWN`). Flight list and detail responses expose a nullable `latest_snapshot` alongside a `briefing_job` object describing active or failed run state. When `latest_snapshot` is `null` and a job is queued or running, the UI renders the neutral checking state with `not_checked` and the advisory notice; marking a flight briefed before a snapshot exists returns HTTP `409`. During a refresh, `latest_snapshot` stays populated alongside a `refreshing` flag so the previous snapshot remains visible.
- **Input consistency:** station selection is fixed when the job is enqueued and restarts by updating the same job row if station pins change. Personal minima, aircraft and user settings are loaded at finalize inside the persist transaction.
- **Deletion and `ON DELETE RESTRICT`:** migration `0001` defines `app.briefing_snapshot.flight_id` and `app.flight.registration_id` with `ON DELETE RESTRICT`:
  - Deleting a flight that already has snapshots deletes those snapshots first in the delete transaction (matching current `DeleteFlight`) and cancels any active job via `ON DELETE CASCADE` on the job table's `flight_id` foreign key. Deleting a flight without snapshots removes the flight and cascades the job immediately.
  - Deleting an aircraft referenced by a flight soft-deletes it (`deleted_at`) rather than hard-deleting because `app.flight.registration_id` is `ON DELETE RESTRICT`, so an in-flight job on an existing flight keeps reading that aircraft cleanly while new flights cannot select it.
  - A worker whose flight vanished mid-job discards the run quietly (`0` rows on the fenced update or flight lock, or a foreign-key violation at finalize) without emitting an alert.
- **Out of scope for v1:** explicit user-triggered job cancellation is not included in v1.

### Status Resource, Client Contract and SSE Seams

- **Status resource:** `/api/flights/{id}/briefing-status` is scoped under the flight, filtered by `user_id` and returns HTTP `404` for other users. Responses send `Cache-Control: private, no-cache`. The status document carries job state, per-source status and partial checks; partial per-source results never carry a rating (`GREEN`, `AMBER`, `RED`, `PURPLE` or `UNKNOWN`).
- **Per-flight sequence:** a per-flight counter row (explicitly not a `bigserial`) is incremented in the same transaction as every job state change and every snapshot insert. That sequence acts as the `ETag` for conditional polling and later as the SSE `Last-Event-ID`.
- **Client polling and non-terminal cap:** clients poll with `If-None-Match` every `1` to `2 s`, backing off to `5 s` up to a `2 min` cap. Clients stop polling on HTTP `404` and follow existing HTTP `401` and session-expiry handling. Reaching the `2 min` cap displays `"result unknown"`, which is not terminal: because backend `max_age` (`6 min`) exceeds the `2 min` poll cap, the job may still finish later, so the next window focus or manual poll resumes polling. Clients accept both HTTP `200` and `202` during rolling upgrades while old and new pods overlap.
- **Failed-refresh degradation:** matching `flight-briefing-frontend/docs/adr/0005-asynchronous-briefing-polling-and-sse.md`, failed-refresh degradation triggers on job state `failed` or on reaching the `2 min` poll cap by calling `recordFlightOnlineFailure(flightId, "error", message, { source: "refresh", snapshotIdAtFailure: previousSnapshotId, isTimeout })` in `src/lib/briefing-trust.ts`, activating `TrustBannerMode` `"refresh_failed"` (treated as a failed refresh rather than offline unless the browser is offline). A failure on a flight without a snapshot has no `GREEN` rating to degrade, yet the banner still displays without showing any rating.
- **SSE seams:** the backend exposes a `Publish(flightID, sequence)` hook (no-op initially, later backed by PostgreSQL `LISTEN`/`NOTIFY` invoked inside the finalize or progress transaction with a small payload over one dedicated listen connection per pod). PostgreSQL `LISTEN`/`NOTIFY` requires a direct database connection, not a transaction-mode connection pooler. When SSE is enabled, handlers clear per-request write deadlines via `http.ResponseController` (verifying Echo v5 response-writer unwrapping before enabling streaming), disable compression on the stream, send a `15 s` heartbeat, rely on HTTP/2 at the gateway and close the stream on `401` or auth expiry so the client falls back to `TrustBannerMode` `"session_expired"` in the trust store and `AuthStatus` `"session-expired"` in the auth provider.

### Limits, Shutdown, Rollout and Verification

- **Limits and retention:** per-user (`5`) and global (`50`) queue caps reject excess enqueues with HTTP `503` and `Retry-After`. A cleanup task deletes terminal jobs after the configured retention window (`7 days`).
- **Observability:** export Prometheus metrics for queue depth, age of oldest queued job, run duration, outcome by failure class, lease reclaims and attempt counts, paired with alerts when oldest queued age exceeds `30 s` or reclaims or failures are sustained.
- **Shutdown budget:** on `SIGINT` or `SIGTERM`, shutdown follows a fixed order inside `terminationGracePeriodSeconds`: stop claiming new jobs, release active leases first using `context.WithoutCancel` (budgeted up to `10 s`), drain in-flight HTTP requests (`ShutdownTimeout = 65 s`), then close the database pool (`75 s` combined). `compose.yaml` (`stop_grace_period: 70s`) and `docs/operations.md` (`>= 70 s`) stay at `70 s` while execution remains synchronous, and both move to `>= 80 s` when the async workers ship so all stages fit cleanly. If `SIGKILL` arrives before leases are released, the sweeper reclaims them after lease expiry.
- **Rollout order:** migration `0003` is purely additive (job and per-flight sequence tables, `CHECK` constraints, partial unique index, index on `(state, lease_until)` and grants to `flight_briefing_app`) and ships before worker code. `api/openapi.yaml` is updated and synced to both backend and frontend repositories.
- **Minimum for the first async release vs. second source:**
  - *Minimum for the first async release:* job and per-flight sequence tables (migration `0003`), in-process worker with PostgreSQL `now()` leases and sweeper, fenced finalize, `202` create/refresh responses, `/api/flights/{id}/briefing-status` with `ETag` and `Cache-Control: private, no-cache`, per-flight cooldown from the job table, queue caps (`503`), terminal job cleanup, no-op `Publish` hook, metrics and the full test matrix below.
  - *Comes with the second source:* multi-source progress fields in the status document, optional batched NOAA AWC station fetches (after measuring missing-station and length limits and testing per-station attribution), PostgreSQL `LISTEN`/`NOTIFY` SSE streaming if polling latency warrants it, and Valkey for shared weather cache, station cooldowns and cross-pod weather in-flight locks when running multiple replicas.
- **Required tests:** before enabling async execution, backend tests must cover:
  - Fake clock and fetcher with injected latency and errors
  - Lease expiry rejecting a zombie finalize
  - Pod killed mid-job (sweeper reclaim)
  - Departure window ending mid-job
  - Personal minima changing mid-job
  - Double create or refresh race (`INSERT ... ON CONFLICT` returning the active job with `202`)
  - `202` and `200` mixed rollout tolerance
  - Cross-pod per-flight cooldown via the job table
  - Database-clock lease comparison (lease expiry and renewal use PostgreSQL `now()`, holding under a skewed pod clock)
  - Deleting a flight or soft-deleting an aircraft mid-job, plus concurrent finalize vs. `DeleteFlight` lock-order race (no deadlock; vanished flight discards quietly)
  - Reference seed change mid-job re-enqueuing the same row
  - `ETag`/`304` conditional polling and `404` for another user
  - Sweeper failing jobs past `max_age`, plus `max_age` boundary test (completes just before `max_age`, fails at or past `max_age` with no snapshot written)
  - Queue cap enforcement returning `503` with `Retry-After`
  - Graceful shutdown releasing active leases
  The frontend test suite must cover a property test proving no `checking`, `queued`, `running`, `failed`, `"result unknown"` or no-snapshot state ever renders `GREEN`, polling back-off and `2 min` non-terminal cap with fake timers, and HTTP `409` on mark-briefed before a snapshot exists.

## Alternatives

- **Keep synchronous HTTP execution:** avoids job tables and polling, but fails against slow multi-source fetches, reverse-proxy timeouts and client disconnects once a second data source arrives.
- **Plain in-process goroutine without persistence:** avoids schema changes and polling state tables, but loses in-flight jobs on restart, provides no cross-pod cooldown or deduplication and offers no durable status for polling.
- **PostgreSQL advisory locks without a job table:** prevents concurrent refreshes per flight, but does not persist queued work across restarts, cannot enforce `max_age` or queue caps cleanly and does not expose durable progress to status polls.
- **Go queue library (such as River):** provides battle-tested worker pools, retries and snoozing out of the box, but introduces a third-party schema and dependency for a single job type whose flight-row fencing, same-row re-enqueue semantics and per-flight sequence coupling fit directly in one small table and `sqlc` queries.
- **Per-source sub-task table:** tracks individual source retries in SQL, but multiplies rows, locks and state transitions when source-level caching already avoids redundant upstream calls on retry. It is the close second if a future source cannot be cached cheaply or requires independent retry schedules across many slow providers.
- **Separate worker deployment and message broker (Valkey or NATS):** scales workers independently, but introduces an extra stateful dependency and operational surface before single-binary PostgreSQL execution is a bottleneck.
- **Ship SSE from day one without polling:** lowers status latency immediately, but couples initial async rollout to proxy streaming, HTTP/2, direct PostgreSQL listen connections and Echo response-writer unwrapping edge cases.

## Consequences

- `POST /api/flights` and `POST /api/flights/{id}/refresh` return HTTP `202` once async execution ships, while clients tolerate both `200` and `202` across rolling upgrades.
- Briefing flows remain single-binary and PostgreSQL-only until multi-replica weather caching justifies Valkey.
- Batching NOAA AWC METAR and TAF requests via comma-separated `ids` may follow as a later optimisation once missing-station behaviour and maximum query length are measured and per-station attribution is tested.
- Every flight list and detail view must handle nullable `latest_snapshot` and the neutral `checking` state without treating `checking` as `PURPLE` or `GREEN`.

## More Information

- [ADR 5: Immutable Briefing Snapshots and Cited Reference Seeds](0005-immutable-briefing-snapshots-and-cited-seeds.md)
- [ADR 7: On-Demand Weather Fetching with In-Memory Cache](0007-on-demand-weather-fetching-with-in-memory-cache.md)
- Frontend companion record: `flight-briefing-frontend/docs/adr/0005-asynchronous-briefing-polling-and-sse.md`
