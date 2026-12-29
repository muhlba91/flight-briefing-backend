# Flight Briefing Backend (Read Me First)

The backend of a briefing assistant for VFR (visual flight rules) flights. The repository is public. It implements PostgreSQL 19 storage with embedded SQL migrations and `sqlc`, generic OIDC PKCE authentication with server-side sessions, a reference aerodrome seed loader with a synthetic dev fixture, settings, station pins, revisioned pilot, minima and aircraft profiles, NOAA AWC METAR/TAF ingestion and parsing, deterministic weather, crosswind and solar daylight evaluation, single-aerodrome quick-check flights with immutable briefing snapshots written by background jobs, which clients can list, poll and cancel, route flights which rate departure, destination and alternate, changes of name, description, departure time, aircraft, alternate and cruise settings, preferred cruise settings per aircraft, a preview of SkyDemon routes from a `.gpx` file with an optional `.flightplan` file, the named data sources of each briefing and public operator details; winds aloft, fuel, W&B, airspace/terrain and NOTAM checks are planned.

## Layout

- `README.md`: purpose, status, the advisory notice, intended use, data sources and route import
- `CONTRIBUTING.md`: CLA, checks and commit style
- `llms.txt`: machine-readable index
- `docs/`: documentation, indexed in `docs/README.md`
- `api/openapi.yaml`: the API contract; `make generate` writes `internal/api/api.gen.go`
- `internal/db/`: PostgreSQL pool, embedded `goose` SQL migrations, reference seed loader, SQL queries and generated `sqlc` code
- `deploy/dev/`: local PostgreSQL init SQL, Dex config and synthetic reference seed fixture (`seed-fixture.yaml`)
- `cmd/`, `internal/`: the Go service (`rules`, `daylight`, `crosswind`, `weather`, `skydemon`, `sources`, `briefing`, `auth`, `profiles`, `api`, `transport`, `configuration`, `logging`)
- `Containerfile`, `compose.yaml`: local Podman setup (PostgreSQL, Dex and smoke-test container profile)
- `Makefile`, `mise.toml`: build and check targets, pinned tools
- `.github/workflows/`: checks, security scans and release-please
- `work/`: gitignored temporary working data, never committed, reviewed or linted

## Safety Rules

- Advisory only: never make or suggest a go/no-go decision.
- Official briefing sources remain mandatory, and the output says so.
- Unknown is never green: missing, stale, unparseable or conflicting data can only make a result worse.
- Calculations run in tested code, never in a language model. A model may escalate a rating, never downgrade it.
- Show the source, timestamp and age of the data behind every flag, and the original text next to any summary.
- List everything that could not be checked.

## Boundaries

- Never commit secrets, personal data, real pilot or aircraft data or copyrighted or access-restricted aeronautical content; use invented test data.

## Working Rules

- Change `api/openapi.yaml` and `internal/db/queries/*.sql` first, then run `make generate`; never edit generated code.
- API error responses carry the HTTP status text and, on each 409 and on a 403, 404, 408, 429 or 503 a client can act on, a `code` from `ErrorCode`. Only the validation messages of a 422 and the blocking registration names of a 409 aircraft type delete conflict are added. A 404 for the resource of the path has none. `/metrics` failures answer a fixed message. Details go to the log.
- Ask the owner before adding a dependency.
- Write in the owner's style: use the `style-write` skill, from the style guide, before creating a file or text.
- Work on a branch; `main` takes changes through pull requests, an agent merges only with the owner's approval; only automated dependency updates merge by themselves.
- Run `make check` when a change is finished.
- Add a decision record to `docs/adr/` in the same pull request when a choice is costly to reverse and had real alternatives; most changes need none. Follow the format of the existing records.
- Never rewrite a merged decision record: add a new one and mark the old one as superseded.
- Commit and push only when asked. Commits follow `CONTRIBUTING.md` and carry no attribution.
