# 23. The GPX File Carries the Route

Accepted, 2026-12-29

## Context

A route needs the SkyDemon `.flightplan` file, an undocumented format, and the `.gpx` file only adds names. The `.gpx` file has positions, names, codes and altitudes, and every other value can come from the app, where the pilot can change it.

## Decision

The `.gpx` file is required and carries the route. The `.flightplan` file is optional: it pre-fills aircraft, departure time and alternate, and refuses an IFR route. Both readers read only what is needed, and values of the request go first.

- **Altitudes:** only the `level` of type `A` of SkyDemon's extension, at the point where a leg starts. The pilot types one altitude for the legs without one. `ele` is not read.
- **Last point:** a `.gpx` file does not say whether it ends with the alternate. Without a `.flightplan` file the pilot says it on 3 or more points; nothing is stored before. The route name only gives a hint.
- **Codes:** a `.gpx` file has no point types, so its code counts as an ICAO code only at departure, destination and alternate, and only in capitals. Every point is matched to the reference data by its position.
- **No second read:** the alternate of the files is stored with the route.

This changes [ADR 10](0010-briefing-job-lifecycle-extensions-and-route-contracts.md) in one point: which route file is required. It changes [ADR 16](0016-a-changed-flight-hides-its-earlier-briefings.md) in one point: a new alternate takes its position from `app.route.plan_meta`, not from the files, and can store the alternate of the flight there besides its name.

## Alternatives

- **The `.flightplan` file as the main file (before, close second):** it has the last point and the point types, but each import depends on an undocumented format.
- **No `.flightplan` file at all:** one format to read, but no pre-fill, no marked alternate and no IFR refusal.
- **Read the last point from the route name:** no question, but a renamed route would silently get another destination.

## Consequences

- IFR routes are only recognized with a `.flightplan` file.
- A typed altitude cannot be changed later.
- On a route from an earlier version, stored without the alternate of its files, an alternate without reference data has only its code, except the one which the flight had before the first change of its alternate.
