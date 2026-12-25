# Data Sources

The backend combines live weather reports fetched on demand from the NOAA Aviation Weather Center Data API with operator-supplied reference aerodrome seed files loaded into PostgreSQL.

## NOAA Aviation Weather Data API

Weather retrieval lives in `internal/weather/awc_client.go` and targets `https://aviationweather.gov` by default (`AWC_BASE_URL`).

- Endpoints: `GET /api/data/metar?ids=<ICAO>&hours=3&format=raw` and `GET /api/data/taf?ids=<ICAO>&format=raw`, sent with `User-Agent: vfr-briefing/1.0`.
- Single-station fetching and global concurrency cap: each station is fetched in its own request because multi-station METAR queries can silently drop stations under upstream load; a client-wide semaphore caps simultaneous outbound requests across all callers at `AWC_MAX_CONCURRENCY` (default 8).
- Stations per briefing: station pins of an aerodrome replace its automatic selection, which takes at most 3 reference stations. The number of pinned stations is not capped; a configurable cap ([ADR 10](adr/0010-briefing-job-lifecycle-extensions-and-route-contracts.md)) is planned.
- Timeouts, header check and size cap: each HTTP request enforces `AWC_TIMEOUT` (default 10 s; startup validates `40 s >= AWC_TIMEOUT * 2 + 250 ms`, i.e. max `19875ms` / `19s` whole seconds), rejects HTTP redirects and reads at most 512 KiB. A METAR answer needs a line of the requested ICAO station; its lines of other stations are dropped, and its lines without a readable station are kept and listed as unreadable. The station is read after modifiers such as `AUTO`, `COR` and `AMD`. Every TAF of an answer must name the requested station. Else the client returns `ErrStationMismatch`. Outbound semaphore wait duration is exported as the Prometheus histogram `weather_awc_semaphore_wait_seconds`.
- Retries and `Retry-After`: HTTP 5xx without a `Retry-After` header and transient transport errors retry once after a 250 ms backoff; HTTP 4xx, HTTP 204 (no content), empty 200 bodies and canceled contexts do not retry. When NOAA AWC returns `Retry-After` on HTTP 429 or 503, the client honors the delay as a per-station failure cooldown capped at 60 s.
- Caching and coalescing: fetched answers are cached in memory per `(kind, station_icao)`, and `singleflight` coalesces concurrent identical fetches. Create, refresh and retried runs use the same lookup. A failed fetch is remembered for 5 s, or for `Retry-After` up to 60 s; requests in that time fail without an upstream call.
- Cache times: a METAR is cached until the next report of its station is due, a TAF for a fixed time, and an answer without a usable current report only briefly. [ADR 13](adr/0013-weather-cache-by-report-schedule.md) has the rules, [`operations.md`](operations.md) the settings and defaults.
- Transaction isolation: a briefing job reads its inputs from PostgreSQL, performs all outbound NOAA AWC requests without holding any database transaction open, then runs the deterministic evaluation and writes the immutable snapshot inside one short transaction.
- Failure degradation: station timeouts, HTTP errors, station mismatches and unparseable responses never abort snapshot creation. Missing stations outside scheduled operating hours are recorded as `not_yet_available` with `expected_at`; other failures are recorded as `missing` or `failed` in `SnapshotInput` and `not_checked`. If all stations fail for an aerodrome, its nine weather checks evaluate to `unknown` while `daylight` still runs.

## External Reference Seed Data

Aerodrome coordinates, elevations, runways, weather stations and default station pins live in the `reference` PostgreSQL schema and are loaded out of band with `flight-briefing-backend seed --file <path>`.

- Public repository posture: no national aeronautical authority data is committed to the repository or bundled into container images. `deploy/dev/seed-fixture.yaml` contains synthetic aerodromes `LZZ1` to `LZZ3` and synthetic stations `LZZ1`, `LZZ2`, `LZZ8` and `LZZ9` for local development and tests. Operators supply their own verified seed YAML at runtime and remain responsible for source attribution and licensing terms.
- Edition validity: each loaded seed creates or updates a `reference.reference_version` row carrying `edition`, `valid_from`, `valid_to` and canonical content `hash`, and updates `reference.source_manifest` (`source = 'seed'`). The backend compares the flight UTC date against `[valid_from, valid_to]` during briefing evaluation and surfaces seed status on `/api/me`, `/api/system/status` and internal `/status`.
- Immutability and rollback: briefing snapshots pin the active seed edition in `app.snapshot_reference`, blocking in-place content edits once cited; see [Seed Immutability and Rollback](maintenance.md#seed-immutability-and-rollback) for canonical hashing, `edition_valid_to` updates, `-r2` fixes and `--allow-older` rollbacks.
