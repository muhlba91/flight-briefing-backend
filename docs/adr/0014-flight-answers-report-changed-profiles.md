# 14. Flight Answers Report Changed Profiles

Accepted, 2026-12-24

## Context

A briefing is rated with the personal minima and aircraft data of its time. When they change afterward, its `green` stays and nothing says that it rests on old values. Each snapshot stores the hash and the verification state of the revisions it used.

## Decision

The flight list and the flight detail carry `changed_profiles`, with `personal_minima`, `aircraft`, both or nothing. It is computed on every read, by comparing the references of the latest snapshot with the current revisions, in one SQL query for both answers.

- **Content, not revision:** minima differ by their hash, aircraft type and registration by their hash or their verification state. Changing the values back removes the entry, and confirming a revision adds it.
- **Doubt counts as a change:** for example minima first saved after a briefing on the default values, or a missing aircraft reference or revision.
- **Clients:** they do not show a `green` while the list is not empty. Stored snapshots and ratings stay, and nothing starts a run.

## Alternatives

- **A new briefing for every change:** spends weather requests on every edit and replaces snapshots which the pilot did not ask to replace.
- **Marking snapshots in the database:** every write of a profile has to mark them and to remove the mark when values change back, and a missed write leaves a `green`. It is the close second.

## Consequences

- Changed station pins, a changed default departure window and new built-in limits are not reported.
- The list can change without a new `briefing_sequence`, so a client which only polls the status does not learn of it.
