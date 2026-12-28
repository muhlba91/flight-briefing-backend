# 20. A Failed Refresh Keeps a Green

Accepted, 2026-12-28

## Context

A refresh during a weather outage replaces a good briefing with `unknown` and reports success. [ADR 11](0011-refresh-only-deduplication-and-server-side-refresh-failure.md) has the server report a failed refresh so that a client does not show the previous `green` as confirmed.

## Decision

A refresh which a weather outage leaves without anything new fails with `weather_unavailable` and keeps the briefing. The [outage rule](../rules.md#refresh-during-a-weather-outage) is narrow: any other fetch error, news in an answer or a change of what the briefing was made with writes a new one. News is decided by comparing the content of each answer with the inputs of the shown briefing, and a different report counts as older only than an input which was current and without a listed gap.

A `green` stays until its normal end after a refresh which the server reports as failed, whatever the reason. The server reports `refresh_failed` as before and adds `refresh_failure`; the app follows with [frontend issue #72](https://github.com/muhlba91/flight-briefing-frontend/issues/72). This changes ADR 11 in this point only.

## Alternatives

- **Compare fetch times instead of content:** an answer is news when it is live or was fetched after the briefing. Simpler and needs no text comparison, but any answer of a source which still works then replaces the briefing, also one which says the same. It is the close second.
- **Fail only when no station could be fetched:** simpler, but cached reports from before the briefing then replace it with a worse one which holds nothing new.
- **Write the snapshot and keep showing the older one:** needs a rule for which briefing counts, on the server and in every client.
- **End the `green` after every failed refresh:** an outage then removes a rating which is as valid as before the refresh.

## Consequences

Accepted limits:

- A `green` stays after any confirmed failed refresh, although a newer report may exist which the server could not fetch; its end time still applies.
- A maintenance page which answers 200 with another station, or empty answers without any error, are not treated as an outage.
- An input holds one report text, so a briefing of a station with a second report of the same issue time, a skipped report, `NIL` or `CNL` is replaced more often than needed.

A refresh during an outage counts as a failed job in the metrics.
