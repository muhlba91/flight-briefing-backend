# Documentation

- `architecture.md`: how the service is built, its data model and its security controls
- `rules.md`: rating levels, embedded limits, METAR/TAF evaluation, crosswind, daylight and staleness rules
- `data-sources.md`: NOAA Aviation Weather Data API client behavior and external reference seed management
- `maintenance.md`: field-by-field upkeep guide for embedded limits, external reference seeds, the dev fixture and the METAR/TAF golden comparison tooling (`scripts/generate_mivek_golden.py` and `scripts/requirements-mivek.txt`)
- `operations.md`: production PostgreSQL roles, environment checklist, timeout budgets, briefing job metrics and alerts, gateway contract and deployment order
- `development.md`: tool setup, local PostgreSQL and Dex setup, checks and releases
- `adr/`: architecture decision records, one file per decision
  - `adr/0001-go-with-echo.md`: Go binary with Echo v5
  - `adr/0002-rest-from-an-openapi-contract.md`: REST API generated from OpenAPI
  - `adr/0003-postgresql-migrations-and-sqlc.md`: PostgreSQL 19, embedded migrations and `sqlc`
  - `adr/0004-generic-oidc-and-sessions.md`: generic OIDC PKCE and server-side sessions
  - `adr/0005-immutable-briefing-snapshots-and-cited-seeds.md`: immutable briefing snapshots and cited reference seeds
  - `adr/0006-versioned-embedded-limits-and-jurisdiction-path.md`: versioned embedded limits and jurisdiction path
  - `adr/0007-on-demand-weather-fetching-with-in-memory-cache.md`: on-demand weather fetching with in-memory cache
  - `adr/0008-own-strict-metar-taf-parser.md`: own strict METAR and TAF parser
  - `adr/0009-asynchronous-briefing-execution.md`: asynchronous PostgreSQL-backed briefing execution and SSE seams
  - `adr/0010-briefing-job-lifecycle-extensions-and-route-contracts.md`: briefing job cancellation, expiry and activity API; the station cap, route import, flight edits and offline cache settings it decides are planned
  - `adr/0011-refresh-only-deduplication-and-server-side-refresh-failure.md`: changes to 9 and 10 for deduplication, cooldown, refresh failures and the order of answers
