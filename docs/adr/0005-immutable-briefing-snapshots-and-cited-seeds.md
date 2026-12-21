# 5. Immutable Briefing Snapshots and Cited Reference Seeds

Accepted, 2026-12-20

## Context

Pilots inspect briefings before flight and review changes after refreshing weather. Recomputing past briefings from live data or overwriting stored ratings would hide what the pilot saw when marking a flight briefed. Reference aerodrome and runway edits pose the same risk if an AIRAC update mutates a seed edition already referenced by existing briefings.

## Decision

Ratings are computed once on flight creation or refresh and frozen in five immutable snapshot tables (`app.briefing_snapshot`, `app.snapshot_input`, `app.snapshot_reference`, `app.finding` and `app.not_checked_item`). Database `BEFORE UPDATE` and `BEFORE DELETE` triggers block in-place updates and require a transaction-local `app.delete_reason` setting before deletion, and `flight_briefing_app` holds no `UPDATE` privilege on snapshot tables.

Every snapshot pins the active reference seed in `app.snapshot_reference` (`kind = 'reference'`) with `ref_id = reference_version.id`, `label = edition` and `hash = reference_version.hash`. Once any snapshot cites a `reference.reference_version` row, the seed loader refuses in-place edits that change content or `edition_valid_from` and returns `ErrSeedEditionImmutable`. Operators publish fixes under a new `airac_edition` name such as `<edition>-r2`. Extending or shortening `edition_valid_to` on a cited edition is permitted in place because the canonical content hash excludes `edition_valid_to`.

Snapshot persistence acquires PostgreSQL's shared transaction advisory lock (`pg_advisory_xact_lock_shared`) and verifies `enabled`, `status`, `current_version_id`, `hash` and `valid_to` on `reference.source_manifest` and `reference.reference_version` before inserting `app.snapshot_reference`. Concurrent edition switches, content hash mutations or `valid_to` changes abort persistence with HTTP 409 so the caller retries against the current seed state.

## Alternatives

- **Recompute briefings on read:** avoids snapshot storage, but changes historical ratings whenever weather expires or reference data updates.
- **Allow in-place seed overwrites for cited editions:** simplifies fixing a typo in an active AIRAC file, but breaks the link between stored findings and the aerodrome coordinates or runways used to compute them. It was the close second.
- **Copy aerodrome and runway rows into every snapshot:** keeps snapshots independent of `reference.*`, but duplicates static reference data on every refresh.

## Consequences

- Historical `reference.reference_version` rows stay in PostgreSQL across AIRAC updates while snapshots reference them.
- Correcting aerodrome, runway, station or pin data on a cited edition requires publishing a new `airac_edition` identifier such as `<edition>-r2`.
- After upgrading to canonical content hashing, operators run `flight-briefing-backend seed --file <path>` once before the first quick check so the stored version hash matches the canonical digest.
- Concurrent seed loads or `valid_to` updates during flight create or refresh return HTTP 409 instead of persisting mixed seed state.
