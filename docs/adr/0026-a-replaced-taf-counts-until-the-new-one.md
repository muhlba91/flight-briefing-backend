# 26. A Replaced TAF Counts Until the New One

Accepted, 2026-12-30

## Context

A TAF is often issued before its validity starts, and NOAA AWC then returns only this newest one. Until it starts, the hazards of the TAF which still holds are missing, and a window which starts before the new validity is not covered.

## Decision

While the newest TAF of a station starts after now and after the earliest window start which uses the station, a second request asks for the TAF valid now. The old one rates until the new one starts, as before an `FM` group, and both cover the window together ([`rules.md`](../rules.md#replaced-taf)). A snapshot holds both. Without the old one the gap is listed and no weather check rates `green`.

This changes two points of earlier records. [ADR 13](0013-weather-cache-by-report-schedule.md): the second answer is cached on its own, at most until the new TAF starts. [ADR 20](0020-a-failed-refresh-keeps-a-green.md): each TAF is compared with the answer of its own request, and the two cover the window together.

## Alternatives

- **The newest TAF alone:** one request per station, but a hazard which holds now disappears with the next issue.
- **Always ask for the TAF valid now:** simpler, but doubles the TAF requests against the limit of AWC.
- **Keep earlier answers (close second):** no further request, but an empty cache after a restart and a station which was not asked before have no old TAF.

## Consequences

- Between the issue of a TAF and its start a briefing needs up to three requests per station.
- When the second request fails, a briefing is not `green`, although the new TAF may cover nearly all of the window.
- The window is never sent to AWC, only the time of the request.
