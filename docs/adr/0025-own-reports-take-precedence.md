# 25. Own Reports Take Precedence

Accepted, 2026-12-30

## Context

The worst `reference` station which reports sets the floor of each check, also when the aerodrome itself reports. A strong wind or low cloud 8 NM away then rates an aerodrome which reports calm and clear, although the wind of neighboring aerodromes often differs entirely.

## Decision

While the METAR or TAF of the aerodrome itself is complete for a check, the reports of that kind of other stations do not rate it. An own report which is missing, incomplete or too old changes nothing. Completeness is judged per check and kind of report ([`rules.md`](../rules.md#station-roles)).

Dangerous weather of another station still counts: thunderstorm, CB and freezing precipitation rate, and a hazard without a check bars `green`. Runway wind shear concerns its own aerodrome and is only named.

Everything else of another station which would not rate `green` is named in a note with the station and its distance. Stations picked as distant proxies are noted for dangerous weather only.

From 2 to 3 h before departure, without a complete own TAF, the current METAR of each station whose TAF gives the forecast still makes a check worse.

## Alternatives

- **The worst station, as before:** never misses a condition nearby, but rates the aerodrome by weather which its own report rules out, so that the rating loses its value.
- **Own reports first without the hazards of others (close second):** simpler, but a thunderstorm 8 NM away moves and can be there before the next report.
- **The nearest report wins:** one rule without completeness, but an incomplete own report would hide what a neighbor reports.

## Consequences

- While the own report is complete, a rating shows only dangerous weather of neighbors; the pilot reads the notes for the rest.
- A broken own report hands the check back to the other stations, so a rating can change from one refresh to the next.
- The daylight check is not affected.
