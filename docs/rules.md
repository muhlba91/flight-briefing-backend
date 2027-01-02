# Briefing Rules and Evaluation

All briefing ratings run in deterministic Go code under `internal/rules`, `internal/weather`, `internal/crosswind`, `internal/daylight` and `internal/briefing`. All legal, aircraft, safety and default personal limits plus global defaults live in `internal/rules/limits.yaml` (`schema_version: 1`, `jurisdiction: AT` and semantic `version`), which is embedded into the binary and strictly validated at startup; the server refuses to start if validation fails. Evaluation engines receive limits from `*rules.Rules` with no duplicate threshold constants in code, and every snapshot records `jurisdiction/version` and the file SHA-256 hash in `app.snapshot_reference` (`kind = 'rules'`) plus `rules_jurisdiction` and `rules_version` in `computed`.

## Rating Levels and Precedence

Each active safety check produces one finding per evaluated aerodrome with a rating and optional sub-type. Awareness notes use `kind: note` with a null rating and never change check ratings or the overall direction.

| Rating | Sub-type | Meaning |
| --- | --- | --- |
| `red` | none | Value breaches a fixed legal, aircraft or safety boundary |
| `unknown` | none | All critical weather or geometry inputs for the check are absent or failed |
| `amber` | none or `incomplete` | Value breaches a personal minimum, triggers a transition/probability callout, rests on recent thunderstorm or freezing precipitation or on a `red` condition forecast shortly after the window, or carries an unverified-aircraft gap |
| `purple` | `judgement` | Steady wind is within limits while gusts meet or exceed a personal or red boundary (`exceeds_red: true` when gusts reach a red boundary) |
| `purple` | `incomplete` | Data looks clear (`green`) but a gap, unknown token, [hazard without a check](#hazards-without-a-check), distant proxy or distant pin, missing aircraft limit, unverified aircraft or expired seed prevents a clear rating |
| `green` | none | All contributing inputs meet personal and fixed boundaries |
| `purple` | `stale` | Client-side only, in place of a `green` whose end has passed or is not known, see [Stale in the App](#stale-in-the-app). `red`, `amber`, `purple` (`judgement` or `incomplete`) and `unknown` are never downgraded |

A station left out because of `BRIEFING_MAX_STATIONS` is listed in `not_checked` and in the missing inputs, but does not change a rating.

Single-check merging (across stations, METAR and TAF groups, and candidate runway comparisons) uses one 7-tier severity order from lowest to highest:

`GREEN < PURPLE incomplete < PURPLE judgement (exceeds_red=false) < AMBER (exceeds_red=false) < PURPLE judgement (exceeds_red=true) < AMBER (exceeds_red=true) < RED`

`AMBER (exceeds_red=true)` represents a reading with steady wind `>= personal` and gust `>= red` on the same reading; it stays above `PURPLE judgement (exceeds_red=true)` (steady `< personal`, gust `>= red`) as the safer direction.

Across checks, `auto_direction` and `overall` use the same 7-tier order with `UNKNOWN` placed between `AMBER (exceeds_red=true)` and `RED`. Awareness notes and planned (`later_phase`) unchecked items are excluded from overall aggregation. Findings sort in display order: `red`, `amber` (`exceeds_red: true`), `purple` `judgement` (`exceeds_red: true`), `unknown`, `amber`, `purple` `judgement`, `purple` `incomplete`, `green`, then `note`. Of equal rating, thunderstorm and freezing precipitation come first.

## Reasons

The app shows the reason of the deciding check as its headline, so a reason names its cause, its station and its time.

- The source of a rating from a TAF group names the group and its hours, such as `(LZZ1 TAF, TEMPO 10-12Z)` or `(LZZ1 TAF, PROB30 TEMPO 12-15Z)`. A rating from the base forecast or from a METAR names none.
- A group which left a visibility or a ceiling unknown follows the sentence: `Visibility group missing or unreadable at LZZ5 (LZZ5 METAR): ////`.

Where a `green` is capped, these causes replace the values of the check, which stay in `values`:

- A hazard without a check: `Hail (GR) reported at LZZ1, not rated`, and for a TAF `Squalls (SQ) forecast at LZZ1 (LZZ1 TAF, TEMPO 10-12Z), not rated`.
- An unrecognized group: `Unrecognized group at LZZ1 (LZZ1 METAR): FOOBAR`.
- A TAF for the window which is not out yet: `No TAF covers your window yet. Expected around 1115Z: refresh then.`, with `since` once that time has passed and `on 27 Dec` on another UTC date than the evaluation. An `unknown` check without any forecast says the same. Without a known time the wording stays as before.

The input summary (`inputs_status.summary`) is stored and read later, so it never says until when a gap lasts:

- A report which is not out yet reads `LZZ3 TAF not yet available, expected around 1115Z`, with `since` and the date as above.
- It does not say that all weather inputs are current when a group limits a degraded check: `1 check limited by an unreadable group` for an unrecognized group or a value reported with slashes, and `limited by an unrated group` for a hazard without a check. Nor does it when a report is [carried over](#reports-of-a-failed-station).

## Stale in the App

The app shows a stored `green` as `purple` `stale` in these cases:

- The latest known time is at or past `Finding.stale_at`, or `stale_at` is missing or unreadable. It is the later of the device clock and the server's clock, which moves with the time passed since its last answer, so that a wrong device clock does not keep a `green` longer.
- No end of the `green` is known: a `green` overall or aerodrome rating has no `green` check, or a `green` list entry has no `earliest_green_stale_at`.
- A read of the briefing or of the flight list failed.
- A run failed, apart from a refresh whose failure the server confirms in `refresh_failure` or the activity list reports first: the `green` then stays until its normal end. A refresh request changes no rating by itself: it stays when the request is refused for a cooldown (`refresh_cooldown`), a full queue (`briefing_queue_full`) or missing reference data (`reference_data_missing`), or is not sent because the app is offline. A refused session makes it `stale`, and in every other case what the next read of the flight reports counts.
- A run has not been confirmed by the server for 2 minutes, or should have ended: 30 s after its `expires_at`, or at `expires_at` while offline.
- Another briefing than the reported one is shown.
- The profiles, cruise settings or reference data changed: `changed_profiles` is not empty, or minima or aircraft data were saved and the flight has not been read again.
- A change of the departure time, aircraft, alternate or cruise settings got no answer and the flight has not been read since.
- The device clock is skewed, or the session has expired.

A briefing from before an answered change of the departure time, aircraft, alternate or cruise settings is removed, not shown as `stale`.

## Reports of a Failed Station

A report whose request failed with an outage error, as listed [below](#refresh-during-a-weather-outage), is taken from the shown briefing and rated again. This holds for every run, not only a refresh. Any answer carries nothing: an unreadable or oversized one, one without a report, or one for another station.

- A METAR is kept until it is `metar_stale_after_min` (90) minutes past its issue, a TAF until the end of its validity. A [replaced TAF](#replaced-taf) is carried in the same way and ends at the start of the newer one, or at its own end when the newer one cannot be trusted.
- Its issue time and dates are judged as of that fetch, so a TAF from the future stays one.
- It keeps the `fetched_at` of its fetch. Its input has status `ok` and `carried_over`, and the input summary says `LZZ1 METAR not fetched, earlier report used` instead of that all inputs are current.
- The findings of a report fetched before the departure refresh window also end at the start of that window, and the flight is not `checked_in_time`.
- An input holds its report and any further report of the same issue time, which are rated again with it. Other lines of an answer, such as an unreadable one, are not kept. So where the shown briefing lists any gap for the station and report type, whatever its status, the carried report bars `green`.

Without a shown briefing, as after a [change of the flight](#changing-a-flight), nothing is carried. Nor is anything carried where the shown briefing held no usable report, also when its answer barred `green`.

When a request for a station fails with such an error, no weather check which depended on that station rates better than on the shown briefing, or ends later, until that earlier rating would have expired:

- A check depended on a station when it rests on a report of it, or when the shown briefing had no usable or only a carried report of it for the aerodrome.
- Where the run rates the check better, the earlier finding stands as it was: rating, reason, values and `stale_at`. The reports it rests on stay listed, and one whose request failed is `carried_over`. An input listed again this way is `held`, as it is not the report of the station in this run: a later run neither carries it nor compares an answer with it. A gap is not listed again.
- Where the run rates it the same or worse, its finding stands and takes the earlier `stale_at` if that is sooner. Each runway end takes the worse of both.
- This holds over consecutive failures and ends at the earlier `stale_at`. A finding without one, as an `unknown` one, is held for `metar_stale_after_min` (90) minutes from its evaluation, which is then its `stale_at`, and does not start again while the request keeps failing.

## Refresh During a Weather Outage

A refresh of a shown briefing fails with `weather_unavailable`, writes no snapshot and is not retried, when all of this holds:

- At least one report fetch failed with an outage error, also a remembered one: the weather service could not be reached, answered with an error status or asked to wait, no request could start in time, or the fetch deadline passed.
- No fetch failed with another error, such as unreadable text, another station or an answer above the size cap.
- No answer of the run is news.
- Nothing else the briefing was made with changed: departure time and window, also the window of the settings, aircraft and its data, cruise settings, also a briefing which records none, minima, stations and their category, also a removed pin, reference data with its state and end date, and rules version. Since it was evaluated, the departure window did not end and the use of a METAR did not change with the time left to departure or arrival. A departure or quick check which is now within the refresh window is no change: the ratings of the shown briefing ended with its start, so keeping it never counts as a check.

Each answer, cached or not, is compared per aerodrome and its role, station and report type with the input of the shown briefing. Of the two TAFs of a [replaced TAF](#replaced-taf), each answer is compared with the input which has its validity start, else the answer for the old one with the older input and the other with the newer input. It is no news in these cases:

- It holds the same report text, or it is empty and the input has no text.
- Its report differs and has an earlier issue time than a sound input.
- It is empty, the input is sound and has a text, and the answer was fetched before it.

An input is sound when its report was current, so neither stale nor `NIL` or `CNL`, and not carried over, and the briefing lists no missing input for its station and report type, as it does for a report from the future, with unconfirmed dates or next to a skipped one. Its report must also be read in full: without an unrecognized group and without a rated value reported with slashes, such as `/////KT`, `////`, `BKN///` or present weather `//`, and without fog which a change group or trend gives without a visibility. A METAR, the first group of a TAF and each `FM` group must give wind, visibility and sky, and a METAR also temperature and dew point. The TAFs of the station in the briefing must together cover the flight window of its aerodrome, from now while the window is running, also when the TAF of another station covers it.

Everything else is news. So is an answer with a report where the input is carried over, and every answer which cannot be compared: where the briefing has no input or a `failed` one, or with a report which cannot be read, is skipped or shares its issue time with another one. An input holds no text of a `NIL` or `CNL` report, so such an answer is news unless its issue time is earlier than the one of a sound input. Only the stations which a briefing holds inputs for count, so none of an aerodrome which is not rated.

The rule is checked when the run ends. It does not apply to other runs, such as a first briefing or one after a change of the flight.

## Limit Bases

Every rated check declares a basis: `legal`, `aircraft`, `safety` or `personal`. Personal minima customize `amber` boundaries only; a looser personal minimum can never relax or override a fixed `legal`, `aircraft` or `safety` red boundary.

## Embedded Limits

All numeric checks evaluate raw unrounded values.

| Check Code | Unit | Green Default | Amber Range | Red Boundary | Red Basis |
| --- | --- | --- | --- | --- | --- |
| `ceiling` | `ft` | `>= 2500` | `1500 <= cig < personal` | `< 1500` | `legal` / `safety` |
| `visibility` | `km` | `>= 8.0` | `5.0 <= vis < personal` | `< 5.0` | `legal` |
| `crosswind` | `kt` | steady `< 10.0` and gust `< 10.0` | steady `>= personal` and `< red`, gust `< red` | steady `>= max_demo - 3.0` | `aircraft` |
| `tailwind` | `kt` | steady `< 5.0` and gust `< 5.0` | steady `>= personal` and `< 10.0`, gust `< 10.0` | steady `>= 10.0` | `safety` |
| `surface_wind` | `kt` | `max(mean, gust) < 15.0` | `personal <= max(mean, gust) <= 25.0` | `max(mean, gust) > 25.0` | `safety` |
| `gust_spread` | `kt` | `gust - mean <= 10.0` | `personal < spread <= 15.0` | `spread > 15.0` | `safety` |
| `dewpoint_spread` | `C` | `>= 3.0` | `< personal` | none | none |
| `thunderstorm` | categorical | no `TS`, `VCTS`, `CB` | `VCTS`, recent `RETS`, `PROB30`/`PROB40`, outer `TEMPO` | active `TS` or `CB` in prevailing or core `TEMPO` | `safety` |
| `freezing_precip` | categorical | no `FZRA`, `FZDZ`, `FZUP` | recent `REFZRA`, `REFZDZ`, `REFZUP`, `PROB30`/`PROB40` | active `FZRA`, `FZDZ` or `FZUP` | `aircraft` / `safety` |
| `daylight` | `min` | landing `<= sunset - 30 min` and takeoff `>= BCMT`; departure of a route: takeoff `>= BCMT` and `<= sunset` | `sunset - 30 min < landing <= ECET` and takeoff `>= BCMT`; departure of a route: `sunset < takeoff <= ECET` | takeoff `< BCMT` or `> ECET`, or landing `> ECET` | `legal` |

`TCU` alone does not trigger `thunderstorm`. Freezing fog (`FZFG`) does not trigger `freezing_precip`; it is evaluated under visibility and ceiling. When no METAR is rated, `dewpoint_spread` emits a `not_provided` entry in `not_checked` with the label `TAF has no T/Td` and no `green` finding row. When the only rated METARs cannot give `green`, the label is `no METAR which can give green`. Whenever a rated METAR which can give `green` exists and no rated METAR gives a spread which counts, `dewpoint_spread` emits a `missing` entry in `not_checked`. When an `own` or `reference` METAR under 2 h is among them, without an unrecognized group, it emits only that entry. Otherwise it also emits a `purple` `incomplete` finding stating `METAR missing temperature/dewpoint`, so the briefing cannot rate `green`.

## Hazards Without a Check

No check rates these reported hazards. Each one is listed in `not_checked` with its group as reported (`not_rated`), and no weather check rates `green`, except for runway wind shear of another station as in [Station Roles](#station-roles). Worse ratings stand.

| Hazard | Groups |
| --- | --- |
| Hail, small hail or snow pellets, ice pellets | `GR`, `GS`, `PL` |
| Squall, funnel cloud | `SQ`, `FC` |
| Volcanic ash | `VA` |
| Dust or sand whirls, sandstorm, dust storm | `PO`, `SS`, `DS` |
| Wind shear | `WS` groups, such as `WS R29`, `WS ALL RWY` and `WS020/24045KT` |
| Recent weather in a METAR | `REGR`, `REGS`, `REPL`, `RESQ`, `REFC`, `REVA`, `REPO`, `RESS`, `REDS`, also with further descriptors or weather, such as `RETSGR` |

- A code counts with any intensity or descriptor and beside other weather, such as `+FC`, `VCFC`, `SHGR` or `-RAPL`.
- A METAR counts while it is used for the rating, its trends when they overlap the window.
- A TAF counts with the conditions and change groups which overlap the window. Wind shear stays until the next `FM` group.
- Rain and snow of any intensity are not in the list: the visibility and ceiling checks rate their effect.
- Recent thunderstorm and freezing precipitation in a METAR, such as `RETS`, `RETSRA` or `REFZRA`, are not in the list: while the METAR counts, the thunderstorm or freezing precipitation check rates them `amber` ("recent weather").

## METAR and TAF Evaluation

Which report lines count for a station is described in [`data-sources.md`](data-sources.md). A TAF answer can hold several TAFs, each over several lines; a trailing `=` ends one. As for METAR, the one with the latest issue time counts, `NIL` and `CNL` included, and with the same issue time an amended or corrected one wins. A TAF which cannot be read is listed with its text and in the missing inputs (`failed`), and no weather check rates `green`, except as in [Station Roles](#station-roles), also when no TAF of the answer can be read. When none can be read, `not_checked` first says `(received, but unreadable)` for the station.

A METAR line which cannot be read is listed with its text in `not_checked` (`missing`), and the METAR of the station once in the missing inputs. When no line can be read, `not_checked` first says `(received, but unreadable)` for the station. As such a line may be the newest report, no weather check rates `green` while the METAR of that station counts for the rating, also when its readable METAR is stale, `NIL` or `CNL`, or when no line could be read, except as in [Station Roles](#station-roles).

An answer with invalid characters counts as a report which cannot be read: for a TAF no weather check rates `green`, for a METAR only while it counts for the rating. It is listed without its text. Skipped reports which are listed with their text are limited to three per station and reason, a TAF to 1,000 bytes and a METAR line to 200 bytes, followed by the number of further ones.

A `NIL` or `CNL` report with further groups lists these groups, and no weather check rates `green`; for a METAR only while it counts for the rating, except as in [Station Roles](#station-roles).

Of two METAR lines or TAFs of a station with the same issue time, `CNL`, `NIL`, `COR` or `AMD` can make one replace the other. Reports which differ only in white space, a trailing `=` or the leading `METAR`, `SPECI` or `TAF` are one. Otherwise which of them holds is unknown: each further one is listed with its text and in the missing inputs (`failed`), and the hazards of all count. No weather check rates `green`, for METAR lines only while the METAR of that station counts for the rating, except as in [Station Roles](#station-roles). Such TAFs also cover no flight window. For TAFs of another station, see [Station Roles](#station-roles).

Evaluation phase depends on `lead = etd_utc - now_utc`. The departure refresh window is the server setting `DEPARTURE_REFRESH_WINDOW` (default 2 h, at most 3 h); it applies to departure and quick-check aerodromes, while the 2 h of destination and alternate are fixed. Where this document says under 2 h or 2 h ahead of a departure or quick check, the window applies:

- Planning (`lead > 12 h`): TAFs covering the target window provide the primary weather evidence; METARs are recorded for context without being rated.
- Day of flight (from the refresh window to 12 h): TAFs are primary; when `lead <= 3 h`, current METARs can escalate `red`, `amber` or `purple` conditions without downgrading a worse TAF or shortening TAF `stale_at` on clear checks. The `green` of an `own` or `reference` METAR counts for a check which no TAF rates, for the wind checks a TAF without a readable speed or gust, and expires `metar_stale_after_min` (90) minutes after the issue of the report. A METAR which lacks a visibility, present weather or a full wind does not rate that check while a TAF rates it, and is listed in `not_checked`, a missing visibility with the present weather the report gives. Without such a TAF the check keeps its `purple` cap. An unreadable cloud base keeps the cap in both cases. The wind checks rate such a METAR together with the TAF, so their value, runway, reason and inputs can come from it, but a check takes its `stale_at` only when the METAR makes it worse or nothing else rates it.
- Departure (`lead` under the refresh window): departure and quick-check aerodromes evaluate current METARs and overlapping TAF groups together and require at least one current `own` or `reference` METAR to rate `green`.
- Destination and alternate, unlike departure and quick check, count a METAR by the time until the arrival instead. Under 2 h it counts together with the TAF. Up to 3 h, when `lead <= 12 h`, it acts as in the day-of-flight bullet, also with a `green` for a check which no TAF rates. Else it is context only. Neither needs a METAR to rate `green` when an `own` or `reference` TAF, or the TAF of a distant pin which covers as in [Station Roles](#station-roles), covers its window.

Under 2 h, `//` present weather of an `own` or `reference` METAR makes no thunderstorm or freezing precipitation check `purple` while another `own` or `reference` METAR, not of a station pinned for its TAF, reports its present weather, also that there is none.

TAF fallback walks `own` first, then `reference` stations from nearest to furthest, then distant pins which cover as in [Station Roles](#station-roles); the first TAF covering the full evaluation window `[W_start, W_end]` satisfies forecast coverage and states any station substitution in the reason line. While the window is running, coverage is needed from now only: from `W_start` to `W_end` still rates, but a TAF which starts between `W_start` and now covers the window.

### Replaced TAF

A new TAF is often issued before it starts. While the newest TAF of a station starts after now and after the window start of an aerodrome, the TAF valid now is asked for too and rates with it:

- The old TAF rates up to the start of the new one, like the forecast before an `FM` group. No group of it which starts there or later rates, and no later part of a group which starts earlier. What cannot be read of it still counts. A new TAF which cannot be trusted, such as one from the future or without an issue time, replaces nothing: then the old one rates in full.
- The new TAF rates from its start, so that the time shortly after the window is split between both.
- Both cover the window together. A finding of the old one ends like one of the new one.
- When the old TAF cannot be fetched and none is [carried over](#reports-of-a-failed-station), or its answer cannot be read, the station and `taf` are `missing` in the missing inputs, `not_checked` says why, and no weather check rates `green`, except as in [Station Roles](#station-roles).
- When the service answers that no TAF is valid now, such as with no report, an ended one or `CNL`, the newest TAF alone leaves a part of the window uncovered. That gap is listed like any other below, and another TAF which covers the window can stand in.
- In both cases the job progress shows the station as `partial`.

Both TAFs are inputs of the briefing, with the validity their report gives. A note on another station stays one note and names the later issue time.

A TAF which does not cover the whole window is a gap in the inputs, so the inputs summary does not say that all weather inputs are current:

- It does not overlap the window and its next issue is still ahead: a missing input `not_yet_available` with the expected time, if one is known. For the TAF of the aerodrome itself it names the substitute, if another TAF covers the window.
- It covers only a part, or its next issue is overdue: listed in `not_checked` with station and window and in the missing inputs, as `not_yet_available` with the expected time while that is ahead, else as `missing`. When an `own` or `reference` TAF, or a covering distant pin TAF, covers the window, only the TAF of the aerodrome itself is listed, with its substitute, and ratings do not change.

The expected time is the opening time of a station which has not opened yet, else the issue time of the next routine TAF which serves the window. It is the first issue listed in the reference data of the station for the season which serves the window and whose time plus `taf_publication_delay_min` (50) is after the evaluation time, so that a late TAF stays expected. It serves the window when its TAF starts no later than the time covered so far (the window start, now while the window is running, or the end of the current TAF) and ends no earlier than the window. While the window is running without a current TAF, any TAF which starts before the window end and lasts until it serves the window. A routine TAF starts at the next full hour after its issue time and lasts `taf_validity_h`. A TAF sent from 30 min before a listed time until the delay after it is that issue. An `AMD`, a `COR` and a TAF sent before the listed time are that issue only when they start where its TAF would. Without listed times for the season or a known validity no time is given: routine TAFs with a validity below 12 h then count as issued every 3 h, longer ones every 6 h (ICAO Annex 3), and without a known validity the next issue counts as ahead until 24 h before the end of the window.

A METAR or TAF issued more than 10 min after the evaluation time is not current data: the gap is listed in `not_checked` and in the missing inputs (`failed`), and no weather check rates `green`, except as in [Station Roles](#station-roles). This also applies to `NIL` and `CNL` reports. If the station and source are in the missing inputs already, that entry stays the only one. Such a METAR line is skipped, so that an older real report wins, and is listed with its raw text within the limits above; if every line is from the future, the station has no METAR. A TAF from the future is skipped and listed in the same way when the answer holds another readable TAF which is current or has no issue time. Else the latest one from the future is rated like one with an unrecognized token, so its hazards stand, but it does not cover the flight window and is listed as `failed` also when it misses the window. Differing TAFs from the future with that issue time are all rated, and the further ones are listed as those with the same issue time.

The dates of a TAF name a day and hour without a month. Except as in [Station Roles](#station-roles), no weather check rates `green` with a TAF which has no issue time, or whose validity starts more than 24 h after its issue time or after the evaluation time. It is treated like a TAF from the future: listed with that reason in `not_checked` and in the missing inputs (`failed`), its hazards stand, and it does not cover the flight window. A TAF without an issue time cannot be ordered among others, so next to a current one it is skipped and listed with its text, and no weather check rates `green`. Without a current TAF with an issue time, all differing forecasts without one are rated, as nothing shows which is newer: `COR` and `AMD` replace none of them. The one which is valid the longest is chosen, and the others are listed as further reports without an issue time. A `NIL` or `CNL` report next to a forecast is skipped and listed with its text. Copies are one. Such answers are cached only for the short recheck time (`data-sources.md`). Otherwise the validity of a TAF may start in the future.

When two sources or groups rate a check the same, the worse value is shown, and a value is worse than none, as for `BKN030` next to `CAVOK`.

Per aerodrome, a user's own station pins replace the default pins of the current version of an enabled reference seed. If a station pin references an ICAO code absent from the active reference seed, `not_checked` and the missing inputs record the missing pin (`missing`); when no valid pinned stations remain, station selection falls back to automatic `own`/`reference`/`distant_proxy` resolution. Fields served only by automatically chosen `distant_proxy` stations, or by distant pins without a covering TAF ([Station Roles](#station-roles)), cap `green` at `purple` `incomplete` while preserving `red` and `amber`. Even when an aerodrome has `own` or `reference` coverage for other checks, any individual check whose rating evidence comes solely from `distant_proxy` stations or distant pins without a covering TAF caps its `green` rating at `purple` `incomplete` and names the distant proxy or distant pin while keeping `red`, `amber` and `purple` `judgement` intact. If all stations fail or return no usable report, all nine weather checks become `unknown` while `daylight` still evaluates from coordinates.

TAF change groups follow strict per-check precedence:

- Prevailing base and `FM` segments evaluate at full severity.
- `BECMG` with weather ends `CAVOK`; without cloud groups the sky stays clear. Fog without a visibility in a `TEMPO`, `PROB` or `BECMG` group, or in a METAR trend, makes the visibility unknown, so it never rates `green`; a `red` or `amber` visibility from before a `BECMG` stays. `MIFG` and `VCFG` leave the visibility as it is.
- `BECMG` transitions are decided per check: improving transitions keep the worse `before` rating until the transition ends, while deteriorating transitions rate `amber` (`BECMG in transition`) unless the settled `after` segment overlaps the core window, in which case full severity stands.
- `TEMPO` groups overlapping the core window evaluate at full severity; `TEMPO` groups overlapping only the outer window downgrade `red` to `amber` (`TEMPO outside core window`).
- `PROB30`, `PROB40`, `PROB30 TEMPO` and `PROB40 TEMPO` groups cap `red` and `amber` conditions at `amber` with a probability callout.
- Wind checks in these groups and in the METAR trends never rank a stronger wind better than a weaker one. Where a group is capped at `amber`, `red`, `amber` with `exceeds_red` and `purple` `judgement` with `exceeds_red` all become `amber` without `exceeds_red`, with the note of the group, and the reason still names the gust. This applies to `TEMPO` outside the core window, to `BECMG` in transition and to `PROB` groups. In `BECMG` and `PROB` groups also `purple` `judgement` for a personal limit becomes `amber`, which in an outer `TEMPO` stays. In `PROB` groups a plain `amber` gets the note too.

METAR trend forecasts (`NOSIG`, `TEMPO` and `BECMG` with optional `FM`, `TL` and `AT` time qualifiers) apply over their 2-hour validity window from the METAR observation time. Overlapping `TEMPO` and `BECMG` trends participate in ceiling, visibility, surface wind, gust spread, thunderstorm, freezing precipitation and runway wind checks using the same core-versus-outer window precedence as TAF change groups; malformed trend qualifiers record an `unknown_group` diagnostic and bar `green`.

Non-own station ceilings and vertical visibility (`VV`) apply a conservative elevation adjustment: `ceiling_at_field_ft = base_at_station_ft + min(0, station_elev_ft - aerodrome_elev_ft)`. A lower reporting station lowers the effective ceiling at the field, while a higher reporting station never raises it. Both raw and adjusted values are stored in `Finding.values`. When `ceiling_at_field_ft` is negative, `Finding.values["ceiling_at_field_ft"]` preserves the raw adjusted value and the `red` rating stands, while `Finding.values["ceiling_display_ft"]` clamps to 0 and `Finding.reason` renders `CIG 0 ft`.

Every `ceiling` finding sets `Finding.values["ceiling_state"]` to one of four values:

- `measured`: a numeric cloud ceiling or vertical visibility resolved without being degraded to `purple` `incomplete` by an unreadable ceiling group.
- `no_ceiling`: clear sky or no `BKN`, `OVC` or `VV` ceiling layer was reported.
- `unreadable`: a ceiling or cloud group (such as `VV///`, `BKN///`, `OVC///` or `///nnn`) was wholly unreadable, or appeared alongside an otherwise clear measured ceiling (such as `BKN040 BKN///`) and degraded the check to `purple` `incomplete`.
- `unavailable`: no usable ceiling data covered the evaluation window (total outage or outside TAF validity).

The METAR and TAF parsers check every token against strict grammar rules. Only a METAR has a `RMK` section, which is kept as remarks and not checked; in a TAF, `RMK` is an unrecognized token and the tokens after it are read like any other. Any unrecognized token, corrupt TAF change group or TAF change group falling outside `[ValidFromUTC, ValidToUTC]` adds an `unknown_group` entry to `not_checked` and prevents affected checks from rating `green` (`purple` `incomplete` at best), except as in [Station Roles](#station-roles), while parsed `red` and `amber` hazards remain active. This holds for every TAF of a station which has not expired, also one which misses the flight window. Contradictory or repeated groups within the same report or TAF group (such as low visibility and `VV001` followed by `CAVOK`, or strong wind followed by calm wind) keep the worse hazard and emit an `unknown_group` conflict diagnostic. Partly unknown slash tokens carrying explicit hazards (such as `///025CB`, `///35G48KT` and `240//G48KT`) preserve the parsed hazard at full severity while marking the missing field unknown.

A quick check and the departure of a route also rate the time shortly after the window, `shortly_after_window_min` (30) from its end, in TAFs and in METAR trends. There `TEMPO` counts in full, as does a `BECMG` with its new values, also during its change and before an `FM`. Only a `red` weather condition and a wind over a `red` limit, also a gust left to judgment, count, as `amber` "after the window". A wind check takes only its rating, reason, inputs and end from that time: its runway, components and runway ends stay those of the window. A report of another station which the own one takes precedence over counts there only with thunderstorm and freezing precipitation ([Station Roles](#station-roles)). A condition which does not make a check worse adds no input to it and does not end it earlier. Nothing else of that time changes a rating, its inputs, its end or what is listed as unchecked, and a check without any rating stays `unknown`.

A METAR which does not count for the rating, as it is context only, gives a note "latest report" (`note_id: latest_report`) for each station when what it observed would rate `red`, which is ceiling, visibility, thunderstorm, CB, freezing precipitation or a wind over a `red` limit. A thunderstorm in the vicinity (`VCTS`) gives it too. A hazard without a check, or recent weather with a hazard, gives the note too. Its trends are left out. A distant proxy is noted for dangerous weather only ([Station Roles](#station-roles)). The note and `values.distance_nm` name the distance of a station which is not the one of the aerodrome. The unchecked item of a stale METAR of the aerodrome itself names the same groups and its age. Neither changes a rating.

The time shortly after the window also gives a note (`note_id: after_window_hazard`) for each aerodrome which names, with their groups and reports, the hazards without a check and fog without a visibility forecast there. `MIFG` and `VCFG` do not count. The note and `values.distance_nm` name the distance of a station which is not the one of the aerodrome. Fog of a TAF which the own one takes precedence over neither adds to this note nor leaves out the fog of another report. A hazard which the reports of the window itself hold is left out, fog only when they give it without a visibility or with one below the personal green limit. It changes no rating.

When a TAF contains an out-of-validity `FM` or `BECMG` group past `ValidToUTC`, the evaluator retains hazard coverage for up to 24 h (`[start, start + 24h)` for `FM` and `[end, end + 24h)` for a settled `BECMG`, trimmed by any later out-of-validity `FM` or `BECMG`). This preserves reported hazards past TAF expiry instead of dropping silently to `unknown`, while bounding persistence to 24 h so an expired TAF does not apply indefinitely. Checks evaluated outside TAF validity never rate `green` (clean checks cap at `purple` `incomplete` in the TAF evaluator itself while hazards stand). The transition from `red` to `unknown` at the exact 24 h cut-off (for example `FM261800 27040KT` for a window starting at `27T18:00`) is intended.

For a partial or expired TAF, the only path to `green` is a separate covering TAF for the target aerodrome that covers the full evaluation window and contains no unknown tokens. Any `red`, `amber` or `purple` `judgement` hazard from the partial or expired TAF still stands, and unknown tokens in either TAF still prevent `green`, except as in [Station Roles](#station-roles).

## Station Roles

What the report of a station may do depends on its pin role, on whether it lies within the limits for a `reference` station, `reference_max_distance_nm` (25 NM) and `reference_max_elev_diff_ft` (1,500 ft), and on whether the own report of the same kind is complete. A distant pin is a pinned station outside these limits, whatever its role. Its category is `distant_pin`. Another station is any but the aerodrome's own.

| Station | Report | What it may do |
| --- | --- | --- |
| another station | TAF, own TAF complete for the check | as in the table below |
| another station | TAF, own TAF not complete for the check | rate as in [METAR and TAF Evaluation](#metar-and-taf-evaluation), whatever its pin role |
| distant pin, elevation within `reference_max_elev_diff_ft` of the aerodrome | TAF | cover the window at any distance, after the TAFs of `own` and `reference` stations |
| distant pin, elevation outside `reference_max_elev_diff_ft` | TAF | no `green` alone, as a distant proxy; `not_checked` names it |
| another station | METAR, own METAR complete for the check | as in the table below |
| `reference`, distant proxy | METAR, own METAR not complete for the check | rate as in [METAR and TAF Evaluation](#metar-and-taf-evaluation) |
| role `taf` or distant pin | METAR, own METAR not complete for the check | make the check worse, never `green`; a distant pin does so for departure, quick check, destination and alternate |

While the own METAR or TAF is complete for a check, the METAR or TAF of another station does not rate it, runway ends included:

| Its report has | What it may do |
| --- | --- |
| thunderstorm, CB or freezing precipitation, also in a trend or as recent weather | rates `amber` or `red`, never `green` or `incomplete` |
| a hazard without a check, except runway wind shear, so also the low-level wind shear of a TAF | bars `green` |
| runway wind shear, such as `WS R29` or `WS ALL RWY` | is listed in `not_checked` and named in the report note |
| unreadable, unrecognized, future or same-time parts, `//` | sets no cap; listed as usual and named in the note |
| anything else | is named in the note |

- A report which only adds a note, or rates one of the two hazard checks as clear, sets no cap, ends no check and is no input of a finding.
- From 2 to 3 h ahead without a complete own TAF for a check which a TAF can rate, the METAR of each station whose TAF rates it also makes it worse, never `green` or `incomplete`, although the own METAR is complete: each station whose TAF covers the window, and while no `reference` station or distant pin covers it, each with a TAF which overlaps it. The dewpoint spread stays with the own METAR.
- Caps which the METAR or TAF of another station sets for unrecognized, unreadable, undated, future or same-time parts, and for TAF groups outside their validity apply only to checks for which the own report of that kind is not complete. Runway wind shear of another station caps only while the own METAR is not complete for the wind checks, and only the checks for which it is not complete. No TAF has a dewpoint, so those of another TAF apply to the dewpoint spread only while the own METAR is not complete for it.
- Where the METAR of a distant proxy is ignored, for destination and alternate, it stays ignored.
- A METAR which can never give `green` (a distant pin, role `taf`, and from 2 h ahead a distant proxy) leaves a check `unknown` when no TAF and no other METAR rates it and the METAR cannot tell it, or only that it is incomplete. `amber`, `red` and judgement still count. Under 2 h a distant proxy alone keeps the check `purple` `incomplete`.
- `//` present weather is listed once for each METAR: of the aerodrome as `present weather sensor inoperative (//)`, of another station with its code. A visibility, wind or dewpoint which a `reference` station lacks is named in `not_checked`.
- A forecast which rests on the TAF of a distant pin is named in a note (`note_id: distant_forecast`), which also says when no report of the aerodrome or of a `reference` station is there.
- The METAR of a station pinned for its TAF is no current local METAR under 2 h.
- The own METAR is complete for a check when it counts, has no unrecognized group, its answer holds no line which is unreadable, from the future or of the same issue time, and it and its trends give the value: a readable sky for the ceiling, a visibility, present weather for thunderstorm and freezing precipitation, both temperatures for the dewpoint spread, and a direction or `VRB` with a speed for the wind checks.
- The own TAF is complete for a check when its answer holds no TAF which is unreadable, from the future, without an issue time or of the same issue time, its own TAFs together cover the window, none has an unrecognized or corrupt group or one outside its validity, and every prevailing segment, `BECMG` change and change group over the window gives the value: a readable sky for the ceiling, a visibility, present weather for thunderstorm and freezing precipitation, and a direction or `VRB` with a speed for the wind checks. A change group has to give only what it changes. Shortly after the window the own TAF has to cover and give the value there too.
- Each other station gives at most one note for its METAR and one for its TAFs, with the `note_id` `other_station_report` or `other_station_forecast`, while the own report of that kind is complete for any check.
- A check which a station other than the aerodrome decides, by METAR or TAF, holds `via_station`, `distance_nm` and `elev_diff_ft` in its `values`. Notes do not.

### Notes on Other Stations

A note names what the reports and the trends, change groups and wind modifiers of a station say and no check rates, within the window: a wind over a personal `green` or a `red` limit, a visibility below the personal `green` limit, fog and other obscurations also without a visibility, precipitation, a cloud base below the personal `green` ceiling or unreadable, a temperature spread below the personal minimum (METAR only), present weather `//`, unreadable groups, a visibility or wind which is missing or cannot be read, and runway wind shear. `FZFG` is named `Freezing fog`. What lies only shortly after the window follows as `after the window: ...`.

Dangerous weather is thunderstorm, CB, freezing precipitation and every hazard without a check except runway wind shear. It is listed although it rates or bars `green`. With such weather within the window, or thunderstorm or freezing precipitation which rates shortly after it, the note ends `Only hazards count.` instead of `Not part of the rating.` A note on unreadable groups which bar `green`, for a check the own report is not complete for, has neither sentence. `values.closing` names the sentence, `hazards_only` or `not_rated`, and is absent without one.

A distant proxy is noted for dangerous weather only. This also applies to its METAR where it is ignored, for destination and alternate within 3 h: that note ends `Not part of the rating.` and replaces the latest report.

The two notes start as follows, before the closing sentence:

- `Report of <ICAO> (<d> NM), <HHMMZ>: <conditions>.`
- `Forecast of <ICAO> (<d> NM), issued <HHMMZ>: <conditions>.`

The times are written in the time display of the user. Two TAFs of a station give one note with the later issue time. Without a readable issue time, the time is left out. `values` holds `station_icao`, `distance_nm`, `elev_diff_ft`, `issued_at_utc` and `conditions`. No note changes a rating.

## Crosswind and Runway Selection

Runway wind evaluation filters the aerodrome's seed runways to `status: open` and `usage: normal` with a finite true heading (`closed_permanently` and `glider_only` runways are excluded).

- Variable direction (`VRB`) evaluates worst-case crosswind and tailwind equal to full wind speed across all directions.
- Variable direction arcs (`dddVddd`) evaluate an analytical worst-case sweep across arc endpoints and the critical angles 90, 180 and 270 degrees. An arc without a span, such as `000V360`, is the full circle.
- Runways with `heading_source: estimated` widen the sweep by +/-7 degrees and emit an unrated informational `estimated_runway_heading` note (`kind: note`, `rating: null`).
- Ratings compare raw floating-point components against limits; values equal to a crosswind or tailwind boundary count as beyond it. Display integers round conservatively (`ceil` for crosswind and tailwind, `floor` for headwind).
- Best runway selection minimizes the combined crosswind and tailwind rating, then breaks ties within a 1.0 kt tolerance by declared distances, paved surface (`Asphalt`, `Bitumen`, `Concrete`), longer length and lexicographic designator.
- Each runway end of the crosswind check (`runway_ends`) shows its worst rating and components across all wind reports which count for the rating, also those which make no check worse. The METAR of another station which is only a note stays out, and an incomplete rating worsens no end. The rating of the check and the chosen runway do not depend on it. Where only reports which can never give `green` have a wind, the crosswind check stays `unknown` and shows their runway ends, wind and favored runway only when an end is `amber`, `red` or a judgement call, never with a `green` end.
- When `registration_id` is null on a quick check, `not_checked` records `aircraft crosswind limit` with reason `not_provided`. Personal minima still trigger `amber` or `purple` `judgement`, and clear crosswinds cap at `purple` `incomplete`.
- When the active aircraft type revision is `unverified`, `SnapshotReference.unverified` is set to `true`, `not_checked` records the unverified profile, `green` crosswinds cap at `purple` (`incomplete`) and `amber` crosswinds carry `sub_type: incomplete`; `red` still stands.

## Solar Ephemeris Daylight Rules

`internal/daylight` computes BCMT, sunrise, sunset and ECET directly from WGS-84 aerodrome coordinates and a date using the Meeus/NOAA ephemeris equations. Each checked time is compared with the solar day in whose civil daylight it lies, which far from Greenwich can be the day before or after its UTC date; a time at night is compared with the day of its UTC date. A night between departure and arrival rates `red`. Civil morning and evening twilight use solar zenith 96.0 degrees; sunrise and sunset use zenith 90.833 degrees. Quick checks evaluate window start `etd_utc - etd_before_min` against BCMT and ECET, and window end `etd_utc + etd_after_min` against sunset minus 30 min and ECET. The departure of a route flight checks the takeoff at `etd_utc`: before BCMT or after ECET it is `red`, after sunset and up to ECET `amber`, without the margin of 30 min ([`adr/0024-the-takeoff-of-a-route-is-checked-at-the-etd.md`](adr/0024-the-takeoff-of-a-route-is-checked-at-the-etd.md)). Its `values` hold no sunset margin.

The reason of that check also names the latest takeoff, in `values` as `latest_takeoff_utc`: the earliest of ECET at the departure and ECET at destination and alternate minus the time of flight there, all on the solar day of the departure. It is left out when destination or alternate have no arrival time or no data, and when no takeoff of that day reaches them between BCMT and ECET. A latest takeoff before `etd_utc` is named as before the departure time.

Destination and alternate are checked at their arrival time alone, not over the hour either side, and against the departure point at `etd_utc`, with or without data of the departure. Each daylight reason names its aerodrome. Display strings round conservatively (`ceil` to whole minute for BCMT and sunrise, `floor` for sunset and ECET).

## Staleness and Reference Seed Validity

`Finding.stale_at` is when the data behind a finding is overtaken. A weather check which rests on a current report ends at the earliest of these, whatever its color, unless it is `unknown` ([`adr/0027-a-rating-expires-when-its-data-is-overtaken.md`](adr/0027-a-rating-expires-when-its-data-is-overtaken.md)):

- The next forecast is due: the first listed TAF issue after the newest TAF of the station, plus `taf_publication_delay_min` (50). It is the first whose time plus the delay is after the fetch, so an answer from the cache does not end later. An amendment, a correction or a TAF sent before the listed time counts as that issue only when it starts where the routine one would and, with `taf_validity_h`, ends no earlier. A finding which rests on a TAF names it in `values.next_forecast_due_utc`. A station without listed issue times has no such end.
- The TAF ends (`valid_to`). With a [replaced TAF](#replaced-taf), findings of both take this end and the one before it from the new TAF.
- A METAR which counts is too old: `min(issued_at + 90 min, scheduled_close_utc)` for scheduled stations, `issued_at + 90 min` for H24 stations (a METAR past this at evaluation time is `stale`). Within the departure refresh window a METAR which rates a departure or quick-check aerodrome counts here, also a clear one.
- The departure refresh window starts (`etd_utc` minus the window), when the briefing was evaluated at or before that. This applies to every aerodrome. `stale_at` is then exactly that time. A finding which rests on a report names it in `values.departure_refresh_utc`, so that a client can recognize the cause.
- The reference seed ends, at `23:59:59Z` of `valid_to`, for seed-dependent checks (`crosswind`, `tailwind`, `daylight` and a `ceiling` from another station).

A finding which rests on no report has none of the report ends. Notes and `daylight` are not affected.

A forecast is overdue when the last listed issue which is due, its time plus the same delay, has not arrived. A note `overdue_forecast` per station and aerodrome says so when a rated check rests on a TAF of the station: `The 1115Z forecast is overdue.`, for a station other than the aerodrome with its name and distance. An issue of another UTC date than the evaluation carries it: `The 1115Z forecast on 25 Dec is overdue.` Ratings and ends stay.

- It has arrived when the newest TAF is issued at most 30 minutes before that issue or later, however late.
- An amendment, a correction and a TAF sent before the listed time must also start no earlier than the routine one, which is at the next full hour, and end no earlier than it would. Without `taf_validity_h` they start exactly where it would.
- A [carried](#reports-of-a-failed-station) TAF counts as of its fetch.
- A station without listed issue times has no note.

### Days Without a Forecast

A listed issue time applies every day, or with `days: mon_fri` from Monday to Friday. With `public_holidays: false` it does not apply on a public holiday of the `country` of its station. Both count by the UTC date of the issue, and a holiday by its own day, not by an observed one. Holidays are the national ones of [`github.com/rickar/cal/v2`](https://github.com/rickar/cal) for AT, CH, CZ, DE, HU, IT, SI and SK ([`adr/0029-public-holidays-come-from-a-go-library.md`](adr/0029-public-holidays-come-from-a-go-library.md)).

On a day on which it does not apply, that forecast is neither expected nor overdue nor the next one due: the end of a rating moves to the next issue which applies, at the latest to the end of the TAF. Ratings do not change. A TAF gap is `not_yet_available` only when the next issue which applies serves the window, else it is `missing`. Issues are searched over 14 days.

A note `off_day_forecast` per station and aerodrome names the next expected forecast when a time listed before it does not apply on its day, and a rated check rests on a TAF of the station or its TAF is a gap: `No forecast expected until 0815Z.`, with `on 27 Dec` on another UTC date than the evaluation, for a station other than the aerodrome `No forecast expected from LZC7 (22 NM) until 0815Z.`

For a client which shows when a briefing runs out, the API computes two values on every read:

- `earliest_stale_at` of a flight is the earliest `stale_at` of the weather checks of its latest snapshot. `daylight` and `unknown` checks are left out, and it is null when no check has such a deadline.
- `checked_in_time` of a flight and of its snapshot is true when the briefing was evaluated at or after `etd_utc` minus the refresh window, with the departure time as it is at the read, and no report carried over by it was fetched before that.

If any UTC day of a checked window falls outside `[valid_from, valid_to]` of the active reference seed, or if the seed is missing or disabled, `not_checked` records the gap. Seed-dependent checks (`crosswind`, `tailwind`, `daylight` and a `ceiling` from another station) then cap at `purple` `incomplete` at best, while `red`, `amber` and non-seed weather checks remain unaffected.

When a departure window has already ended (`etd_utc + etd_after_min < now_utc`), `POST /api/flights` rejects the request with HTTP 422 on `etd_utc`. Refreshing an existing past-window flight via `POST /api/flights/{id}/refresh` records `departure window has already ended` (`stale`) in `not_checked` and caps every `green` finding along with `auto_direction` and `overall` at `purple` `incomplete`, while `red`, `amber`, `purple` `judgement` and `unknown` stand.

## Changed Profiles

A snapshot is rated with the personal minima, aircraft data, reference data and, for a route, cruise settings of its time. Flight list and detail name in `changed_profiles` what differs from the latest snapshot ([`adr/0014-flight-answers-report-changed-profiles.md`](adr/0014-flight-answers-report-changed-profiles.md), [`adr/0018-changed-reference-data-counts-as-a-change.md`](adr/0018-changed-reference-data-counts-as-a-change.md), [`adr/0022-flights-keep-their-own-cruise-settings.md`](adr/0022-flights-keep-their-own-cruise-settings.md)), and clients do not show a `green` while the list is not empty.

- `personal_minima`: the hash of the current minima differs from the one in the snapshot, or minima exist now and the snapshot used the default values.
- `aircraft`: the hash or the `unverified` state of the current aircraft type or registration revision differs from the snapshot. It is never set without a registration. Deleted registrations and types are resolved as in a refresh.
- `reference_data`: the snapshot does not cite the current version of an enabled seed with its hash, or that version now ends before the date the snapshot used. A missing citation or date counts too. An extended end date is not reported.
- `cruise_settings`: only for a route flight. The snapshot records no cruise settings, as one of an earlier version, or other ones than the flight has, or the flight of an earlier version has none stored yet, or it has one which the type of its registration no longer has.

Without a snapshot the list is empty.

## Changing a Flight

`PATCH /api/flights/{id}` changes the departure time, the aircraft, the alternate and the [cruise settings](#cruise-settings), besides name and description. Aerodrome, route files and departure window stay.

- A change is another departure time as an instant, another aircraft, another alternate code or other cruise settings. `alternate_icao` of `null` or empty removes an alternate, also one of which only the position is known. The same values again change nothing.
- A change is checked like a new flight: the departure window has not ended, a route has an aircraft with a usable cruise speed, a quick check has no alternate, its aerodrome is in the reference data, and a newly chosen aircraft is active. An aircraft which stays may have been deleted since, as for a refresh. Without reference data the change is refused.
- A new alternate gets its position and name as on creation of a route. Another code does not keep the name of the alternate before it.
- A change queues a run by itself and cancels an active one. It removes the mark and hides every earlier snapshot, so no rating is shown until a run succeeds, also after a failed or canceled run and also when the old values are set again ([`adr/0016-a-changed-flight-hides-its-earlier-briefings.md`](adr/0016-a-changed-flight-hides-its-earlier-briefings.md)).

## Cruise Settings

A cruise setting is a key of `cruise_profiles.profiles` of the aircraft type, matched exactly. A route flight and an aircraft can hold 1 to 3 of them, one as the default, which sets all speeds and times ([`adr/0022-flights-keep-their-own-cruise-settings.md`](adr/0022-flights-keep-their-own-cruise-settings.md)). A quick check has none.

- A new route flight copies the settings of the request, else the preferred ones of the registration, else `cruise_default.profile` of the type, else it has none, also when the type has tables. Settings with empty `options` and an empty `default` count like `null` in every request. The `.flightplan` file is not read for them.
- A flight of an earlier version has no settings until its next refresh or edit which queues a run, which copies those of its aircraft. Until then `changed_profiles` lists `cruise_settings`. A flight which has none for another reason stays so until the pilot chooses.
- A setting of the flight which the type no longer has is left out with a warning, and without the default one the flight uses the settings of its aircraft. The next refresh or edit which queues a run stores them, hides the earlier briefings as any changed setting and warns in its answer.
- Saving a type, also by an import, removes preferred settings which it does not have from its registrations, and so does moving a registration to another type. Without the preferred default one, the whole preference is removed. The answer to the save warns.
- `PUT /api/aircraft/registrations/{id}/perf-options` saves or removes the preferred settings. It adds no revision and changes no flight.
- `PATCH /api/flights/{id}` with `perf_options` sets those, and `null` takes those of the aircraft again. Another aircraft of the same type keeps the settings. One of another type replaces them with its own, and the answer warns, unless the request sends settings.
- Saving or importing a type warns when `cruise_default.profile` is not one of its cruise profiles.

## Route Briefing

A route flight rates its departure, destination and alternate, not the way between them ([`adr/0015-the-worst-aerodrome-sets-the-rating.md`](adr/0015-the-worst-aerodrome-sets-the-rating.md)). The points along the route are not rated, and `not_checked` always lists `Weather between the aerodromes` (`later_phase`).

- The departure is rated over the departure window, by default `etd_utc - 15 min` to `etd_utc + 60 min`, its daylight at `etd_utc` alone. Destination and alternate are rated over `eta_window_min` (60) either side of their arrival time, with a core window of `core_eta_window_min` (30) either side.
- The arrival times follow from `etd_utc` alone. When `etd_before_min` or `etd_after_min` is larger than `eta_window_min`, `not_checked` says that destination and alternate are not rated for such a departure (`not_provided`); no rating changes.
- Arrival times are still air times from the current aircraft data, as in the route preview, computed for every briefing. The snapshot keeps the times it used in `aerodromes`.
- The worst aerodrome sets `overall`, and `deciding` names it with its role. With equal ratings the first of departure, destination and alternate is named.
- An aerodrome has data when the reference data has its code within 0.5 NM of its point. An alternate of which only the code is known matches by its code. Without data or without an arrival time it gets no findings, is listed in `not_checked` and counts so: departure and destination as `unknown`, which only `red` outranks, and the alternate as `purple` `incomplete`, which bars `green` and keeps every worse rating. No arrival time means that the aircraft has no usable cruise speed anymore.
- Without an alternate nothing changes. An alternate which is the destination (same code or within 0.1 NM) is not rated again and is listed in `not_checked` without any effect on the rating.
- A round trip rates its aerodrome twice, with findings, inputs and unchecked items of their own, told apart by `subject_role`. A gap in `inputs_status.missing_inputs` names its role the same way, except one of the reference data, and the summary sentence names a shared station once. Stations are selected per aerodrome, `BRIEFING_MAX_STATIONS` applies to all of them together, and a shared station is fetched once.
- After the departure window has ended, every `green` of all aerodromes is capped as for a quick check, also while the arrival is still ahead.
- Changes since the mark compare by aerodrome, role and check, and also name another cruise setting.

## Route Preview

A preview of a SkyDemon route rates nothing. It gives distances and times, and says in `warnings` what it could not determine.

- The `.gpx` file is required and gives the route: positions, route name, point names and codes and the altitude of each leg. The `.flightplan` file is optional and pre-fills: of it only the registration, departure time, alternate, flight rules and positions are read, and aircraft, departure time, alternate and [cruise settings](#cruise-settings) of the request go first ([`adr/0023-the-gpx-file-carries-the-route.md`](adr/0023-the-gpx-file-carries-the-route.md)). A file with invalid XML, a DTD, another root element, no route, a duplicate element, a missing or invalid position, fewer than 2 points, more than 500 legs, 10,000 elements, 32 levels of nesting or 100 attributes on an element, or above 2 MiB, is rejected with HTTP 422 and a code for the reason, as is a `.flightplan` file with an unknown leg type, no leg, rules other than VFR or a departure time before 2000-01-01 or after 2100-01-01 00:00 UTC. Rejections name no content of the file.
- The altitude of a leg is the `level` of SkyDemon at the point where the leg starts, type `A`, 0 to 60000 ft above mean sea level. Another type is refused (`unknown_altitude_type`), as is another value (`invalid_altitude`). `ele` is not read, and neither is the level of the last point. Every leg without one takes `missing_altitude_ft` of the request and is marked `altitude_typed`. Without it a preview has no speeds and times, and no flight is created (`altitude_required`). A stored altitude cannot be changed.
- With both files, their points must be within 0.002 degrees of latitude and longitude of each other. The `.gpx` file may have one more point for the alternate, which is not a leg. A file with other points or another number of them is rejected with HTTP 422.
- Without a `.flightplan` file, on 3 or more points, `last_point` of the request says whether the last point is the alternate or the destination. Until then a preview has all points, `last_point_required` and no destination, alternate, legs or totals, and no flight is created (`last_point_required`). `last_point_hint` names what the route name suggests: it ends with the name of the last point or of the one before. `last_point` is separate from `alternate_icao`. With a `.flightplan` file the file decides, and on 2 points the second one is the destination; a `last_point` which contradicts either gives a warning.
- Every point takes the aerodrome of the reference data within 0.5 NM. A four-character code of the `.gpx` file counts as an ICAO code only at departure, destination and alternate and only as written in capitals, and then that aerodrome goes first. Aerodromes along the route are not landings.
- A departure, destination or alternate without data keeps such a code of the `.gpx` file, or else its coordinates, with a warning. When the reference data has that code at another place, the code is not used, also with a warning. An alternate chosen by its code takes the position of the reference data. Without data it takes the one of the files when the `.gpx` file gives that code to the alternate and the reference data has no aerodrome there. Otherwise only its code is known, without distance and time.
- Warnings also cover a code which differs from the aerodrome at the point, more than one aerodrome within 0.5 NM of a departure, destination or alternate for which the `.gpx` file gives no ICAO code, an alternate with the code of the destination or within 0.1 NM of it, and reference data which is not current at the departure time, or now when that time is missing or in the past.
- Names, codes and the registration of the files follow the rules of a flight title; others are left out with a warning.
- The aircraft is the requested one, else the active one which the file names, the preferred or the last used one, with a warning when the file names none of the user's. An unverified profile gives a warning, as does a preview without any aircraft, which has no times.
- The speed of a leg comes from the cruise table of the default cruise setting, never of another chosen one, interpolated by the level of the leg, with the level taken as pressure altitude. Above the table the speed of its highest point is used with a warning, below it the one of its lowest point. Without a usable table the default cruise speed applies, with a warning. Speeds below 10 kt are not used; without any other speed there are no times, with a warning.
- Distances are great circles and courses are initial true courses. Times assume still air: wind is not included. The total and the alternate time round up to whole minutes; the alternate is flown at the speed of the last leg.
- A departure time which is missing or in the past gives a warning and no arrival times.
