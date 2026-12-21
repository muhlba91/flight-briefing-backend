# 6. Versioned Embedded Limits and Jurisdiction Path

Accepted, 2026-12-20

## Context

Legal VFR minima, aircraft crosswind margins, safety thresholds and station matching defaults govern every automated briefing rating. These boundaries must come from one validated source, remain immutable at runtime unless reviewed, and be recorded on every briefing snapshot while keeping a clean path to additional jurisdictions later.

## Decision

All legal, aircraft, safety and default personal limits live in one embedded YAML file (`internal/rules/limits.yaml`) declaring `schema_version: 1`, `jurisdiction: AT` and a semantic `version`. The binary parses and strictly validates this file at startup and refuses to start if validation fails.

Evaluation engines (`internal/weather`, `internal/crosswind`, `internal/daylight` and `internal/briefing`) receive `*rules.Rules` or explicit typed threshold structs as inputs and hold no duplicate threshold constants. Every briefing snapshot records `jurisdiction/version` and the SHA-256 digest of `limits.yaml` in `app.snapshot_reference` (`kind = 'rules'`) along with `rules_jurisdiction` and `rules_version` in `computed`, so stored snapshots stay self-contained without needing the rule file later.

When another country is added later, per-country rule sets can move into additive PostgreSQL tables with import and export plus an automatic migration, while the evaluation engines keep the same typed threshold inputs.

## Alternatives

- **Database-stored per-country limits from day one:** supports editing limits without a release, but adds schema, import/export endpoints and review risk before a second jurisdiction exists. It was the close second.
- **Per-country embedded YAML files forever:** avoids database tables when cross-border support arrives, but forces a binary rebuild and release whenever another country's limits are added or adjusted.
- **Go constants across engine packages:** removes YAML loading, but splits limits across packages and drops a single versioned file hash for snapshot provenance.

## Consequences

- Changing any legal, aircraft or safety limit requires a reviewed change to `internal/rules/limits.yaml`, a `version` bump and passing tests.
- Evaluation engines return explicit errors if a caller omits required fixed red limits.
- Other Austria-specific assumptions remain explicit in code until multi-jurisdiction support lands: day-VFR civil twilight boundaries (BCMT and ECET at solar zenith 96.0 degrees), the 5.0-degree Austria default magnetic variation fallback used by `internal/db/seed.go` when validating `heading_source: estimated` (`designator * 10 + mag_var` within 0.01 degrees) if an aerodrome omits `mag_var_deg` (while `internal/crosswind` reads the stored `true_heading` and sweeps +/-7 degrees around it whenever `heading_source` is `estimated`), `Europe/Vienna` local time and DST for scheduled METAR hours, and the external official briefing link to Austro Control.
