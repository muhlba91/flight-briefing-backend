# 12. Green Ends Two Hours Before Departure

Accepted, 2026-12-24

## Context

From 2 h before departure a `green` weather rating of the departure or target aerodrome needs a current METAR. A briefing made earlier can rest on the TAF alone. If its `green` findings are stale only when the forecast ends, it stays `green` through the departure, although a new one at that time cannot be.

## Decision

A `green` weather finding of a departure or target aerodrome, evaluated 2 h or more before departure, gets a `stale_at` of at most `etd_utc` minus 2 h. Where this limit applies, `stale_at` is exactly that time, so that a client can name the cause. Worse ratings, notes, daylight and destination and alternate aerodromes keep their `stale_at`.

## Alternatives

- **Keep `green` and show a text:** needs no earlier `stale_at`, but the rating still claims more than the data supports, above all for a briefing read offline. It is the close second.
- **End `green` at the end of the flight window:** does not cover a forecast which ends later than that, and still shows `green` at departure without an observation.

## Consequences

- A briefing made early needs a refresh before the flight. Without a connection it shows its `green` findings as stale from 2 h before departure.
- `earliest_green_stale_at` of flight list and detail follows.
- Snapshots are immutable, so the rule applies to new snapshots only.
