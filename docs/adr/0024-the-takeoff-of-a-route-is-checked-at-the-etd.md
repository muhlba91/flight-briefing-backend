# 24. The Takeoff of a Route Is Checked at the ETD

Accepted, 2026-12-29

## Context

[ADR 15](0015-the-worst-aerodrome-sets-the-rating.md) checks the daylight of a route departure over the whole departure window, as a quick check does. The end of that window counts as a landing there: a takeoff before sunset can rate `amber` or `red`, although nothing lands at the departure and the arrivals are checked on their own.

## Decision

The daylight check of the departure of a route rates the takeoff at the ETD: before BCMT or after ECET `red`, after sunset and up to ECET `amber`, else `green`, without a margin before sunset. Destination and alternate stay at their arrival, and a quick check keeps its window.

The reason also names the latest takeoff: the latest ETD with which the takeoff and the landing at destination and alternate are before ECET of the day of departure. It is left out when an arrival time or aerodrome data is missing, and when no takeoff of that day fits.

This changes ADR 15 in one point: the daylight of the departure.

## Alternatives

- **The departure window, without the sunset margin (close second):** covers a late takeoff, but rates `amber` or `red` for an ETD which is legal, and the window of the settings is meant for weather.
- **The window as before:** one rule for quick checks and departures, but it treats the takeoff like a landing.

## Consequences

- A takeoff later than the ETD is covered only by the latest takeoff, which the pilot has to read.
- A route departure and a quick check of the same aerodrome and time can differ in daylight.
