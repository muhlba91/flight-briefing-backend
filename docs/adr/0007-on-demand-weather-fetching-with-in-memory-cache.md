# 7. On-Demand Weather Fetching with In-Memory Cache

Accepted, 2026-12-20

## Context

Quick-check briefings need current METAR and TAF reports from the NOAA Aviation Weather Center (AWC) Data API. Weather retrieval must avoid holding database transactions open, bound concurrent outbound requests and prevent rapid bursts against the upstream service without adding unnecessary background infrastructure.

## Decision

The backend fetches METAR and TAF reports on demand during flight creation and refresh via `internal/weather/awc_client.go`, outside any PostgreSQL transaction. Each station is queried in its own HTTP request because multi-station upstream queries can drop stations under load.

An in-memory per-station TTL cache configured by `AWC_METAR_CACHE_TTL` and `AWC_TAF_CACHE_TTL` pairs with `singleflight` request coalescing and a global outbound concurrency semaphore bounded by `AWC_MAX_CONCURRENCY` (default 8). Transient 5xx or transport errors retry once after a 250 ms backoff; HTTP 429 or 503 responses with `Retry-After` apply a per-station failure cooldown capped at 60 s, and manual refreshes honor `AWC_REFRESH_COOLDOWN` (default 15 s). The backend runs no background weather poller and keeps no persistent weather archive; only raw reports used in a briefing are stored in `app.snapshot_input`.

## Alternatives

- **Background polling into PostgreSQL:** keeps local weather rows warm for fast reads, but polls unused stations continuously, adds scheduler failure modes and builds an unneeded weather archive. It was the close second.
- **Valkey:** shares cached weather across replicas, but introduces another stateful service to operate for a single-replica deployment.
- **Direct uncached fetches on every request:** removes cache state, but sends repeated identical requests to NOAA AWC during rapid refreshes or nearby airfield checks.

## Consequences

- Cache misses add upstream NOAA AWC round-trip time to `POST /api/flights` and `POST /api/flights/{id}/refresh`.
- Restarting the service clears cached reports; `singleflight` and the global concurrency cap prevent cold-start request spikes.
- Refreshing a flight within `AWC_REFRESH_COOLDOWN` returns the cached report rather than querying NOAA AWC again.
