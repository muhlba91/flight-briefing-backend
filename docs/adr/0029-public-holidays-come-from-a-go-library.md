# 29. Public Holidays Come From a Go Library

Accepted, 2027-01-02

## Context

Some stations issue no TAF on the public holidays of their country. Without these days the app expects a forecast which does not come and ends ratings for it. The server needs the holidays per country, also for years ahead.

## Decision

The national public holidays come from [`github.com/rickar/cal/v2`](https://github.com/rickar/cal) (BSD-3-Clause), compiled into the server. A station names the issue times which [skip them](../rules.md#days-without-a-forecast). The library is the source of truth: AT, CH, CZ, DE, HU, IT, SI and SK have its calendar as given, and the seed refuses the flag for any other country. There is no fetch job, no storage and no correction file.

## Alternatives

- **OpenHolidays API:** open data with regional holidays and corrections without a release. It is the close second, but needs a fetch job, storage and a rule for an outage.
- **Nager.Date:** covers many countries, with the same needs as OpenHolidays.
- **Thunderbird iCal files:** maintained by volunteers per country, without a common mark for days off, and to be fetched and parsed.
- **Own rules:** no dependency, but every change of law and every Easter date is then ours.

## Consequences

Accepted limits:

- A change of law arrives with a release of the library and of the server. v2.1.38 lacks Hungary's 24 December, which only expects a forecast which does not come. The server corrects nothing itself.
- A listed day which is no holiday any more drops a forecast which is issued, so the rating ends later, at the latest with its TAF.
- Regional holidays are left out where the library keeps them apart. Its list for CH holds holidays of single cantons.
