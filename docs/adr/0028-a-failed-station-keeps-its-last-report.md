# 28. A Failed Station Keeps Its Last Report

Accepted, 2027-01-02

## Context

When the request for one station fails while others answer, a new briefing is written without that station. A thunderstorm which only its report named is then gone, although the report has not expired. [ADR 20](0020-a-failed-refresh-keeps-a-green.md) keeps the old briefing only when no answer is news.

## Decision

A report whose request failed in an outage is taken from the shown briefing and [rated again](../rules.md#reports-of-a-failed-station) until it expires. It is marked as carried over, and one fetched before the departure refresh window does not count as a check within it. Only a failed request carries, never an answer.

Carrying a report does not cover an answer which barred `green` without a usable report. So a failed request also holds the ratings themselves: no weather check which depended on the station rates better than on the shown briefing [until that rating would have expired](../rules.md#reports-of-a-failed-station).

This changes ADR 20 in two points: a carried report is never the baseline for an earlier one, and a departure which entered the refresh window during an outage keeps its briefing.

## Alternatives

- **List the hazards of the lost report:** names the danger without rating it. It is simpler and is the close second, but the flight then turns better because a request failed.
- **Keep the whole old briefing whenever a station fails:** one unreachable station then holds back the news of all others.
- **Read the last report from the weather cache:** the cache is shared and keeps no link to a briefing, so a run could rate a report which the pilot never saw.

## Consequences

Accepted limits:

- A carried report can have a newer one which the server could not fetch.
- An input keeps its report and the further ones of the same issue time, not the other lines of the answer. A gap which the shown briefing lists for the station and report type therefore bars `green`, also one whose cause is not lost.
- A change of the flight hides the shown briefing, so nothing is carried or held in the next one.
- A held rating can be worse than fresh data of other stations would make it. One without an end is held for the time a METAR lasts.
