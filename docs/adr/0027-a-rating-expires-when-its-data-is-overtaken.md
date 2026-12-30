# 27. A Rating Expires When Its Data Is Overtaken

Accepted, 2026-12-30

## Context

A weather finding is stale when its METAR is 90 min old or its TAF ends, and a `green` also 2 h before departure ([ADR 12](0012-green-ends-two-hours-before-departure.md)). A TAF covers up to 30 h while the next one is issued every few hours, so a rating outlives newer forecasts. An `amber` or `red` never ends early, although the newer report may be worse.

## Decision

Every weather finding which rests on a report, whatever its color, is stale at the earliest of: the next listed TAF issue plus the publication delay (`taf_publication_delay_min`, 50), the end of the TAF, the METAR which counts turning 90 min old, and the start of the departure refresh window when it was evaluated before that. The next issue counts from the time the TAF was fetched. Within the window a METAR which rates the departure counts, also a clear one. The window is a server setting, 2 h by default and at most 3 h, and applies to departure and quick check also where a METAR becomes required.

This replaces ADR 12 in two points: the end at the window applies to every color and every aerodrome, and the window can be set.

## Alternatives

- **End only `green`, as before (close second):** fewer expired ratings, but an `amber` then looks confirmed although a newer forecast may be `red`.
- **A fixed time after the briefing:** needs no issue times, but ends ratings which nothing overtook and keeps others which a new forecast did.
- **Let the app compute the ends:** no new stored time, but every client then needs the issue times and the delay.

## Consequences

- A briefing expires more often and the pilot refreshes more often.
- A station without listed issue times keeps the other ends.
- An amendment is not foreseen and does not end a rating.
- Snapshots are immutable, so a stored rating keeps its end.
