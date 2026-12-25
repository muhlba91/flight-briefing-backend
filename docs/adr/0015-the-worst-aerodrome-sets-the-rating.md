# 15. The Worst Aerodrome Sets the Rating

Accepted, 2026-12-25

## Context

A route briefing rates departure, destination and alternate, but shows one rating. Any of them can lack reference data or an arrival time.

## Decision

Each aerodrome is rated on its own, and the worst one sets the overall rating in the order of the checks: `green`, `purple` `incomplete`, `purple` `judgement`, `amber`, `purple` `judgement` with `exceeds_red`, `amber` with `exceeds_red`, `unknown`, `red`. The answer names the deciding aerodrome with its role; with equal ratings the order is departure, destination, alternate.

- **Departure or destination without data or arrival time:** `unknown`, which only `red` outranks. The flight cannot happen without them.
- **Alternate without data or arrival time:** `purple` `incomplete`. It bars `green`, as a diversion is not checked, and keeps every worse rating.
- **Alternate which is the destination:** not rated again, listed, without effect on the rating.
- **No alternate:** no effect.
- **Daylight:** the departure over its whole departure window, as a quick check does, destination and alternate at their arrival time and, as the flight starts there, the departure point at `etd_utc`.

## Alternatives

- **Rating without the alternate:** the pilot plans to divert there, so a `green` would claim what was not checked.
- **`unknown` for an alternate without data:** would hide an `amber` of departure or destination, and many alternates have no data.
- **A combination of the checks over all aerodromes:** loses which aerodrome decides, and mixes the two ends of a round trip.
- **Departure daylight at the ETD only:** rates `green` where a quick check of the same aerodrome and time does not.

## Consequences

- Findings, inputs, unchecked items and changes since the mark carry the role of their aerodrome.
- Weather between the aerodromes is not rated, and every route briefing lists that.
