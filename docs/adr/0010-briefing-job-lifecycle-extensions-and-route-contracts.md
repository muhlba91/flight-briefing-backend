# 10. Briefing Job Lifecycle Extensions and Route Contracts

Accepted, 2026-12-21

## Context

[ADR 9](0009-asynchronous-briefing-execution.md) established PostgreSQL-backed asynchronous briefing execution, lease renewal, fenced finalization and conditional status polling, while deferring user-triggered cancellation and run-history inspection. Adding multi-aerodrome route flights (departure, destination and alternate), editable flight details, user-visible job recovery and configurable offline cache preferences introduces lifecycle, contract and outbound-budget decisions that extend ADR 9 and [ADR 7](0007-on-demand-weather-fetching-with-in-memory-cache.md) without rewriting merged decision records.

## Decision

### Execution Expiry and Terminal Retention

- **Separate active expiry from retention:** split job lifetimes into two explicit timestamps on `app.briefing_job`. `expires_at` is set at enqueue to `enqueued_at + max_age` (default 6 min, configurable); the sweeper marks overdue active jobs `expired`, and finalization rejects expired rows so stale runs never write snapshots. `retain_until` is set on completion to `finished_at + retention` (default 7 days, configurable) so periodic cleanup removes terminal rows (`succeeded`, `failed`, `canceled`, `expired`) and the activity view can flag jobs scheduled for pruning.

### Cancellation and Flight-Edit Superseding

- **User-triggered cancellation:** extend `app.briefing_job.state` with `canceled` and `expired`, and expose `POST /api/flights/{id}/briefing-jobs/{job_id}/cancel` (scoped by `user_id` and `job_id` so a click cannot cancel a newer run). Cancellation updates an active job (`queued` or `running`) to `canceled`, bumps the per-flight sequence and cancels the in-process worker context when running on the same pod. Across pods, lease renewal and fenced finalization require `WHERE state = 'running' AND claimed_by = $me AND attempt = $n`; zero affected rows abort the worker and roll back any snapshot insert. User-canceled runs incur no per-flight refresh cooldown penalty because upstream weather traffic stays bounded by the station cache.
- **Flight edits:** editing evaluation-affecting flight fields (`etd_utc`, departure window, aircraft, alternate or route) cancels any active job (`cancel_reason = 'superseded'`) and inserts a fresh `queued` job (`trigger = 'edit'`) in the same transaction, preserving per-run history under the single-active-job partial unique index. Metadata-only edits (`title`, `description`, `keep`, `keep_until`) do not cancel or enqueue briefing jobs.

### Rating-Free Progress, Deduplicated Refresh and Activity View

- **Rating-free live progress:** `app.briefing_job.progress` and `GET /api/flights/{id}/briefing-status` expose stage and per-station or per-aerodrome fetch progress without any rating or provisional direction, preserving the single-immutable-snapshot boundary of [ADR 5](0005-immutable-briefing-snapshots-and-cited-seeds.md). A refresh request that hits an existing active job returns HTTP 202 with `already_running: true` alongside the active job.
- **Activity endpoint and security boundary:** expose user-scoped `GET /api/briefing-jobs` (HTTP 404 for foreign job IDs) returning flight reference, `trigger`, `state`, `attempt`, timestamps, `retain_until`, rating-free fetch progress and allow-listed safe `error_code` and message values. Raw server logs, stack traces, SQL errors, worker `claimed_by` identifiers and duplicate raw weather payloads are never returned by the job API; verbatim observations stay on `app.snapshot_input`. Retrying a terminal job enqueues a new run through the normal refresh path rather than mutating the terminal row.

### Configurable Station Cap, Route Import Contract and Cache Settings

- **Configurable station cap:** replace the fixed 8-station cap referenced in ADR 9 with a configurable limit (`BRIEFING_MAX_STATIONS`, default 20 unique stations per briefing) applied after deduplicating stations across departure, destination and alternate. If exceeded, station selection distributes capacity fairly across all aerodromes (`own`, `reference`, `taf`, `distant_proxy`) and emits `not_checked` entries for skipped stations.
- **JSON route upload and round-trip finding identity:** route imports accept JSON payloads (`flightplan_xml`, `gpx_xml`) on a stateless `POST /api/routes/preview` endpoint and persist immutable `app.route` rows on flight creation, keeping the JSON-only HTTP 415 middleware, CSRF checks, centralized NUL and UTF-8 validation and OpenAPI code generation uniform. Route import endpoints allow a 5 MiB request body and enforce a 2 MiB per-file XML limit with strict XML decoding that rejects DTDs and entity expansion. Add a nullable `subject_role` column (`quick_check`, `departure`, `destination`, `alternate`) on `app.finding` so round-trip flights sharing the same departure and destination ICAO never collide.
- **Server-backed offline cache settings:** persist user offline cache preferences in `app.settings` using the nullable-inherit convention: `offline_cache_days_past` (0 to 7, default 1), `offline_cache_days_future` (1 to 14, default 3) and `offline_cache_max_flights` (1 to 50, default 20).
- **Additive rollout:** deliver the asynchronous execution changes in three additive stages so `main` stays buildable and usable after every merge: database schema and worker core, then HTTP cutover and status polling, then the activity view.

## Alternatives

- **Deliver partial ratings as each aerodrome completes:** shows earlier results on slow routes, but risks anchoring the pilot on an early `GREEN` before a `RED` hazard arrives at another aerodrome and duplicates evaluation outside immutable snapshots.
- **Expose raw error strings or weather payloads in the job API:** aids ad-hoc debugging, but leaks internal infrastructure details and duplicates upstream data into a second retention surface.
- **Remove the station cap entirely:** simplifies multi-aerodrome collection, but permits unbounded outbound weather fan-out; a configurable default of 20 covers multi-aerodrome VFR routes while bounding upstream load.
- **Use `multipart/form-data` for route uploads (close second):** standard for file uploads, but adds a content-type exception to the JSON-only HTTP 415 middleware and extra multipart boundary handling for small UTF-8 XML files.
- **Mutate terminal job rows back to `queued` on retry:** avoids inserting a new row, but erases failure history and races with terminal job cleanup.

## Consequences

- Existing merged records ([ADR 5](0005-immutable-briefing-snapshots-and-cited-seeds.md), [ADR 7](0007-on-demand-weather-fetching-with-in-memory-cache.md), [ADR 9](0009-asynchronous-briefing-execution.md)) stay intact while this record governs the amended cancellation, expiry, station cap, route upload and activity contracts.
- Every `app.briefing_job` query and cancel or retry endpoint enforces `user_id` scoping and omits raw internal diagnostics and worker identities.
- Multi-aerodrome and round-trip flights evaluate without ICAO collisions or silent station drops.

## More Information

- [ADR 9: Asynchronous Briefing Execution](0009-asynchronous-briefing-execution.md)
- Frontend companion record: `flight-briefing-frontend/docs/adr/0006-briefing-job-cancellation-activity-and-offline-cache.md`
