# 3. PostgreSQL, Embedded Migrations and sqlc

Accepted, 2026-12-19

## Context

The backend stores versioned aeronautical reference data, revisioned pilot and aircraft profiles, user sessions and immutable flight briefing snapshots. Safety-relevant checks require strict schema constraints, transactional updates, per-user isolation and an audit trail that application code cannot mutate in place.

## Decision

The service uses [PostgreSQL](https://www.postgresql.org) 19 accessed through [pgx](https://github.com/jackc/pgx) v5 (`pgxpool`), embedded [goose](https://github.com/pressly/goose) v3 SQL migrations, and [sqlc](https://sqlc.dev) pinned in `mise.toml` to generate typed Go queries from hand-written SQL.

Migrations run through the `migrate` subcommand in an init container built from the same image as `serve`, connecting under a non-superuser owner role (`flight_briefing_owner`) with `goose`'s PostgreSQL session locker so concurrent migration runs serialize safely. Reference seed YAML files are loaded separately via the `seed --file <path>` subcommand under `DB_OWNER_URL` rather than embedded in migrations, because real AIP-derived reference data must not be committed to the public repository. `serve` connects under a separate least-privilege runtime role (`flight_briefing_app`) and stays not ready on `/readyz` while the applied schema version is older than the migrations embedded in the binary; a newer schema version is allowed. Grants, snapshot immutability triggers and deletion rules are documented in [Architecture](../architecture.md#database-migrations-and-immutability).

## Alternatives

- **SQLite:** simpler for a single host, but lacks database role separation and concurrent multi-pod operation in Kubernetes.
- **GORM or Ent ORM:** hides generated SQL, encourages runtime reflection or large codegen graphs and makes PostgreSQL-specific constraints, lateral joins and trigger-guarded immutability harder to verify.
- **Plain `pgx` without `sqlc`:** avoids a code generator, but leaves SQL syntax, column types and scan order unchecked until runtime. It was the close second.
- **Migrate inside `serve`:** would put owner credentials and DDL privileges in the serving process.
- **Separate migration image or Job:** decouples schema rollout from the pod image and risks version mismatch or extra rollout orchestration.
- **Seed as a Go migration:** couples external reference data updates to schema migrations and binary releases, and would commit AIP-derived data into the public repository.

## Consequences

- Every query change updates `internal/db/queries/*.sql` and regenerates `internal/db/sqlc/`; `make generate-check` fails CI when generated code is stale.
- Deployments run `flight-briefing-backend migrate` as an init container from the same image with `DB_OWNER_URL` before `serve` runs with `DB_APP_URL`; `/readyz` returns 503 until the schema reaches the binary's embedded migrations.
- Operators supply the reference seed YAML file at runtime (none is baked into the container image) and run `flight-briefing-backend seed --file <path>` with `DB_OWNER_URL` after `migrate`.
- Migrations must remain backward-compatible with the previous application version (expand and contract) so rolling upgrades keep older pods serving against a newer schema.
- Tests require PostgreSQL with a database name ending in `_test` and fail rather than skip in CI when the database is unavailable.
