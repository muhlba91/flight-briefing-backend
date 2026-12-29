# 22. Flights Keep Their Own Cruise Settings

Accepted, 2026-12-29

## Context

The cruise setting of a route comes only from its `.flightplan` file and cannot be changed. After an aircraft change it is lost, and the times use the default speed without notice.

## Decision

A route flight stores its cruise settings in `app.flight.perf_options`: 1 to 3 keys of the cruise profiles of the aircraft type, one of them the default, which sets the times. They are copied on creation from the choice of the pilot, else the preferred settings of the registration (`app.registration.preferred_perf_options`), else the default profile of the type, else there are none. The `.flightplan` file is not read for them.

- **A copy:** saving preferred settings changes no flight. They are not part of a registration revision, so saving them keeps the confirmation.
- **Changes:** new settings are a change of the flight as in [ADR 16](0016-a-changed-flight-hides-its-earlier-briefings.md). An aircraft of another type replaces them with its own, unless the same request sends others.
- **Gaps:** a flight of an earlier version takes the settings of its aircraft on its next refresh, or with an edit which queues a run. A setting which the type no longer has is left out, and without the default one the flight uses those of its aircraft. A refresh or such an edit stores them, and replacing a setting is a change of the flight, also on a refresh. A preferred setting which the type no longer has is removed when the type is saved, or when the registration moves to another type. The answer which replaces or removes a setting says so.
- **Briefings:** each route briefing records the settings it used in `flight_params`. This changes [ADR 14](0014-flight-answers-report-changed-profiles.md) in one point: `changed_profiles` also lists `cruise_settings`, when the latest briefing omits `perf_options` or records other settings than the flight has, the flight is from an earlier version and has none stored yet, or the type no longer has a setting of the flight.

## Alternatives

- **Read the preference live until the pilot chooses (close second):** flights would follow a corrected preference, but their times and briefings would change without any action on the flight.
- **Preferred settings in the registration data:** they would be part of imports and the history, but each change would need a new confirmation although no aircraft data changed.
- **A table per setting:** allows references to the profiles, but those are keys in a JSON document of a revision.

## Consequences

- Flights of earlier versions use the default speed until a refresh, an edit which queues a run or a choice of the pilot. The column is null for them, and the JSON `null` for a flight without settings, which a refresh leaves as it is.
- Their earlier briefings list `cruise_settings` in `changed_profiles` until the settings are stored and a new run succeeds.
- A renamed or removed cruise profile gives the flights which chose it a warning until their next run, and other times when it was their default.
