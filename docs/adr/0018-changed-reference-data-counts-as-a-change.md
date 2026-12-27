# 18. Changed Reference Data Counts as a Change

Accepted, 2026-12-27

## Context

A briefing cites the reference seed edition it was made with. After another edition is loaded, or the seed is disabled, its `green` stays and nothing says that aerodromes, runways, stations or default pins may differ.

## Decision

`changed_profiles` also carries `reference_data`. With a snapshot, it is absent only when the latest one cites the current version of an enabled seed with its hash and that version ends no earlier than the date the snapshot used, so a missing citation or date counts as changed. The hash leaves out the end date: an extended edition marks nothing, a shortened one does.

This changes [ADR 14](0014-flight-answers-report-changed-profiles.md) in one point: which entries `changed_profiles` names. The rest of it applies to the new entry too. Changed default station pins, which it lists as not reported, are part of the hash and are reported now.

## Alternatives

- **A field of its own:** names the data more precisely, but clients need a second rule to withhold a `green`. It is the close second.
- **Compare only the records which the briefing used:** marks fewer flights, but needs a comparison per flight and misses records which the new edition adds.

## Consequences

- A new edition marks every flight with a briefing until it is refreshed, also one which the change does not concern.
- Clients must accept the new entry.
