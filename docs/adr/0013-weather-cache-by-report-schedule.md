# 13. Weather Cache by Report Schedule

Accepted, 2026-12-24

## Context

[ADR 7](0007-on-demand-weather-fetching-with-in-memory-cache.md) caches METARs for 5 min and TAFs for 10 min after the fetch, whatever their schedule, and a refresh skips this cache. Most of these requests return a known report, and the NOAA Aviation Weather Center (AWC) allows 100 requests per minute and blocks clients above that. In samples of December 2026, January 2025 and July 2026, METARs reach AWC 2 to 6 min after their issue time, about 12 min at two hourly stations, and only the hourly stations sent reports outside their schedule.

## Decision

This record replaces only the following points. Everything else in ADR 7 and [ADR 9](0009-asynchronous-briefing-execution.md) stays valid.

- **METAR:** a METAR is cached until its issue time plus the report interval of the station plus a margin of 1 min, at most 20 min after the fetch. A station without a known interval counts as 30 min.
- **TAF:** a TAF is cached for 40 min after the fetch, at most until 1 min after its validity ends.
- **Recheck:** an answer is cached for at least 1 min. An answer without a usable current report is cached for exactly that: no report, `NIL`, `CNL`, unreadable, issued more than 10 min in the future, or a METAR answer with any unreadable or future line. The same holds when the newest report is a special one (`SPECI`), whose issue time does not tell when the next routine report is due.
- **One lookup for every run:** create, refresh and retried runs use the same cache. The refresh bypass and `AWC_REFRESH_COOLDOWN` are removed, so a refresh no longer differs from the retried run of ADR 9, which reuses the cache. `JOB_REFRESH_COOLDOWN` stays.

The five cache durations are settings; the 1 min after a TAF ends and the 10 min for reports issued in the future are fixed. A failed fetch is remembered as before.

## Alternatives

- **TAF time in slices of the day instead of from the fetch:** amendments come at irregular times, so slices give no fresher data. It is the close second.
- **A special rule per station which sends special reports:** adds station data to maintain for few reports.
- **A refresh which skips the cache:** shows a special report or an amendment at once, but spends requests on reports which are mostly unchanged.

## Consequences

- A special METAR can show up to 20 min late and a new or amended TAF up to 40 min late, also after a refresh.
- A late METAR is asked for again only when a briefing is requested; there is no poller.
- A route with 20 stations can need 40 requests, so a request limit is planned with route briefings.
- The cache is per instance.
