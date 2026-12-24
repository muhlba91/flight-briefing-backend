# Briefing Rules and Evaluation

All briefing ratings run in deterministic Go code under `internal/rules`, `internal/weather`, `internal/crosswind`, `internal/daylight` and `internal/briefing`. All legal, aircraft, safety and default personal limits plus global defaults live in `internal/rules/limits.yaml` (`schema_version: 1`, `jurisdiction: AT` and semantic `version`), which is embedded into the binary and strictly validated at startup; the server refuses to start if validation fails. Evaluation engines receive limits from `*rules.Rules` with no duplicate threshold constants in code, and every snapshot records `jurisdiction/version` and the file SHA-256 hash in `app.snapshot_reference` (`kind = 'rules'`) plus `rules_jurisdiction` and `rules_version` in `computed`.

## Rating Levels and Precedence

Each active safety check produces one finding per evaluated aerodrome with a rating and optional sub-type. Awareness notes use `kind: note` with a null rating and never change check ratings or the overall direction.

| Rating | Sub-type | Meaning |
| --- | --- | --- |
| `red` | none | Value breaches a fixed legal, aircraft or safety boundary |
| `unknown` | none | All critical weather or geometry inputs for the check are absent or failed |
| `amber` | none or `incomplete` | Value breaches a personal minimum, triggers a transition/probability callout or carries an unverified-aircraft gap |
| `purple` | `judgement` | Steady wind is within limits while gusts meet or exceed a personal or red boundary (`exceeds_red: true` when gusts reach a red boundary) |
| `purple` | `incomplete` | Data looks clear (`green`) but a gap, unknown token, distant proxy, missing aircraft limit, unverified aircraft or expired seed prevents a clear rating |
| `green` | none | All contributing inputs meet personal and fixed boundaries |
| `purple` | `stale` | Client-side only, on a stored `green` rating: when a device clock passes `Finding.stale_at`, or when the client cannot confirm the briefing (failed read, failed or expired refresh, run without a final state after 2 minutes, another reported snapshot, skewed device clock, expired session), or when `changed_profiles` is not empty, and after a save of minima or aircraft data until the flight is read again; `red`, `amber`, `purple` (`judgement` or `incomplete`) and `unknown` are never downgraded |

Single-check merging (across stations, METAR and TAF groups, and candidate runway comparisons) uses one 7-tier severity order from lowest to highest:

`GREEN < PURPLE incomplete < PURPLE judgement (exceeds_red=false) < AMBER (exceeds_red=false) < PURPLE judgement (exceeds_red=true) < AMBER (exceeds_red=true) < RED`

`AMBER (exceeds_red=true)` represents a reading with steady wind `>= personal` and gust `>= red` on the same reading; it stays above `PURPLE judgement (exceeds_red=true)` (steady `< personal`, gust `>= red`) as the safer direction.

Across checks, `auto_direction` and `overall` use the same 7-tier order with `UNKNOWN` placed between `AMBER (exceeds_red=true)` and `RED`. Awareness notes and planned (`later_phase`) unchecked items are excluded from overall aggregation. Findings sort in display order: `red`, `amber` (`exceeds_red: true`), `purple` `judgement` (`exceeds_red: true`), `unknown`, `amber`, `purple` `judgement`, `purple` `incomplete`, `green`, then `note`.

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
| `thunderstorm` | categorical | no `TS`, `VCTS`, `CB` | `VCTS`, `PROB30`/`PROB40`, outer `TEMPO` | active `TS` or `CB` in prevailing or core `TEMPO` | `safety` |
| `freezing_precip` | categorical | no `FZRA`, `FZDZ`, `FZUP` | `PROB30`/`PROB40` | active `FZRA`, `FZDZ` or `FZUP` | `aircraft` / `safety` |
| `daylight` | `min` | landing `<= sunset - 30 min` and takeoff `>= BCMT` | `sunset - 30 min < landing <= ECET` and takeoff `>= BCMT` | takeoff `< BCMT` or landing `> ECET` | `legal` |

`TCU` alone does not trigger `thunderstorm`. Freezing fog (`FZFG`) does not trigger `freezing_precip`; it is evaluated under visibility and ceiling. When no METAR is rated, `dewpoint_spread` emits a `not_provided` entry in `not_checked` with the label `TAF has no T/Td` and no `green` finding row. Whenever at least one rated METAR exists and none provides both temperature and dewpoint, `dewpoint_spread` emits a `purple` `incomplete` finding stating `METAR missing temperature/dewpoint` plus a `missing` entry in `not_checked`, so the briefing cannot rate `green`.

## METAR and TAF Evaluation

Evaluation phase depends on `lead = etd_utc - now_utc`:

- Planning (`lead > 12 h`): TAFs covering the target window provide the primary weather evidence; METARs are recorded for context without being rated.
- Day of flight (`2 h <= lead <= 12 h`): TAFs are primary; when `lead <= 3 h`, current METARs can escalate `red`, `amber` or `purple` `incomplete` conditions without downgrading a worse TAF or shortening TAF `stale_at` on clear checks.
- Departure (`lead < 2 h`): departure and quick-check aerodromes evaluate current METARs and overlapping TAF groups together and require at least one current `own` or `reference` METAR to rate `green`. Destination and alternate aerodromes include an available `own` or `reference` METAR when target ETA is under 2 h, but do not require a METAR to stay `green` when a covering `own` or `reference` TAF exists.

TAF fallback walks `own` first, then `reference` stations from nearest to furthest; the first TAF covering the full evaluation window `[W_start, W_end]` satisfies forecast coverage and states any station substitution in the reason line.

A TAF which does not cover the whole window is a gap in the inputs, so the inputs summary does not say that all weather inputs are current:

- It does not overlap the window and its next issue is still ahead: a missing input `not_yet_available` with the expected time. For the TAF of the aerodrome itself it names the substitute, if another TAF covers the window.
- It covers only a part, or its next issue is overdue: listed in `not_checked` with station and window and in the missing inputs, as `not_yet_available` with the expected time while that is ahead, else as `missing`. Nothing is listed when an `own` or `reference` TAF covers the window.

A METAR or TAF issued more than 10 min after the evaluation time is not current data: the gap is listed in `not_checked` and in the missing inputs (`failed`), and no weather check rates `green`. This also applies to `NIL` and `CNL` reports. If the station and source are in the missing inputs already, that entry stays the only one. Such a METAR line is skipped, so that an older real report wins, and is listed with its raw text, for at most three lines per station with 200 bytes each, followed by the number of further lines; if every line is from the future, the station has no METAR. Such a TAF counts like one with an unrecognized token, so its hazards stand. The validity of a TAF may start in the future.

If a user station pin references an ICAO code absent from the active reference seed, `not_checked` records the missing pin (`missing`); when no valid pinned stations remain, station selection falls back to automatic `own`/`reference`/`distant_proxy` resolution. Fields served only by `distant_proxy` stations cap `green` at `purple` `incomplete` while preserving `red` and `amber`. Even when an aerodrome has `own` or `reference` coverage for other checks, any individual check whose rating evidence comes solely from `distant_proxy` stations caps its `green` rating at `purple` `incomplete` and names the distant proxy while keeping `red`, `amber` and `purple` `judgement` intact. If all stations fail or return no usable report, all nine weather checks become `unknown` while `daylight` still evaluates from coordinates.

TAF change groups follow strict per-check precedence:

- Prevailing base and `FM` segments evaluate at full severity.
- `BECMG` transitions are decided per check: improving transitions keep the worse `before` rating until the transition ends, while deteriorating transitions rate `amber` (`BECMG in transition`) unless the settled `after` segment overlaps the core window, in which case full severity stands.
- `TEMPO` groups overlapping the core window evaluate at full severity; `TEMPO` groups overlapping only the outer window downgrade `red` to `amber` (`TEMPO outside core window`).
- `PROB30`, `PROB40`, `PROB30 TEMPO` and `PROB40 TEMPO` groups cap `red` and `amber` conditions at `amber` with a probability callout.

METAR trend forecasts (`NOSIG`, `TEMPO` and `BECMG` with optional `FM`, `TL` and `AT` time qualifiers) apply over their 2-hour validity window from the METAR observation time. Overlapping `TEMPO` and `BECMG` trends participate in ceiling, visibility, surface wind, gust spread, thunderstorm, freezing precipitation and runway wind checks using the same core-versus-outer window precedence as TAF change groups; malformed trend qualifiers record an `unknown_group` diagnostic and bar `green`.

Non-own station ceilings and vertical visibility (`VV`) apply a conservative elevation adjustment: `ceiling_at_field_ft = base_at_station_ft + min(0, station_elev_ft - aerodrome_elev_ft)`. A lower reporting station lowers the effective ceiling at the field, while a higher reporting station never raises it. Both raw and adjusted values are stored in `Finding.values`. When `ceiling_at_field_ft` is negative, `Finding.values["ceiling_at_field_ft"]` preserves the raw adjusted value and the `red` rating stands, while `Finding.values["ceiling_display_ft"]` clamps to 0 and `Finding.reason` renders `CIG 0 ft`.

Every `ceiling` finding sets `Finding.values["ceiling_state"]` to one of four values:

- `measured`: a numeric cloud ceiling or vertical visibility resolved without being degraded to `purple` `incomplete` by an unreadable ceiling group.
- `no_ceiling`: clear sky or no `BKN`, `OVC` or `VV` ceiling layer was reported.
- `unreadable`: a ceiling or cloud group (such as `VV///`, `BKN///`, `OVC///` or `///nnn`) was wholly unreadable, or appeared alongside an otherwise clear measured ceiling (such as `BKN040 BKN///`) and degraded the check to `purple` `incomplete`.
- `unavailable`: no usable ceiling data covered the evaluation window (total outage or outside TAF validity).

The METAR and TAF parsers check every pre-`RMK` token against strict grammar rules. Any unrecognized token, corrupt TAF change group or TAF change group falling outside `[ValidFromUTC, ValidToUTC]` adds an `unknown_group` entry to `not_checked` and prevents affected checks from rating `green` (`purple` `incomplete` at best), while parsed `red` and `amber` hazards remain active. Contradictory or repeated groups within the same report or TAF group (such as low visibility and `VV001` followed by `CAVOK`, or strong wind followed by calm wind) keep the worse hazard and emit an `unknown_group` conflict diagnostic. Partly unknown slash tokens carrying explicit hazards (such as `///025CB`, `///35G48KT` and `240//G48KT`) preserve the parsed hazard at full severity while marking the missing field unknown.

When a TAF contains an out-of-validity `FM` or `BECMG` group past `ValidToUTC`, the evaluator retains hazard coverage for up to 24 h (`[start, start + 24h)` for `FM` and `[end, end + 24h)` for a settled `BECMG`, trimmed by any later out-of-validity `FM` or `BECMG`). This preserves reported hazards past TAF expiry instead of dropping silently to `unknown`, while bounding persistence to 24 h so an expired TAF does not apply indefinitely. Checks evaluated outside TAF validity never rate `green` (clean checks cap at `purple` `incomplete` in the TAF evaluator itself while hazards stand). The transition from `red` to `unknown` at the exact 24 h cut-off (for example `FM261800 27040KT` for a window starting at `27T18:00`) is intended.

For a partial or expired TAF, the only path to `green` is a separate covering TAF for the target aerodrome that covers the full evaluation window and contains no unknown tokens. Any `red`, `amber` or `purple` `judgement` hazard from the partial or expired TAF still stands, and unknown tokens in either TAF still prevent `green`.

## Crosswind and Runway Selection

Runway wind evaluation filters the aerodrome's seed runways to `status: open` and `usage: normal` with a finite true heading (`closed_permanently` and `glider_only` runways are excluded).

- Variable direction (`VRB`) evaluates worst-case crosswind and tailwind equal to full wind speed across all directions.
- Variable direction arcs (`dddVddd`) evaluate an analytical worst-case sweep across arc endpoints and the critical angles 90, 180 and 270 degrees.
- Runways with `heading_source: estimated` widen the sweep by +/-7 degrees and emit an unrated informational `estimated_runway_heading` note (`kind: note`, `rating: null`).
- Ratings compare raw floating-point components against limits; values equal to a crosswind or tailwind boundary count as beyond it. Display integers round conservatively (`ceil` for crosswind and tailwind, `floor` for headwind).
- Best runway selection minimizes the combined crosswind and tailwind rating, then breaks ties within a 1.0 kt tolerance by declared distances, paved surface (`Asphalt`, `Bitumen`, `Concrete`), longer length and lexicographic designator.
- When `registration_id` is null on a quick check, `not_checked` records `aircraft crosswind limit` with reason `not_provided`. Personal minima still trigger `amber` or `purple` `judgement`, and clear crosswinds cap at `purple` `incomplete`.
- When the active aircraft type revision is `unverified`, `SnapshotReference.unverified` is set to `true`, `not_checked` records the unverified profile, `green` crosswinds cap at `purple` (`incomplete`) and `amber` crosswinds carry `sub_type: incomplete`; `red` still stands.

## Solar Ephemeris Daylight Rules

`internal/daylight` computes BCMT, sunrise, sunset and ECET directly from WGS-84 aerodrome coordinates and the UTC flight date using the Meeus/NOAA ephemeris equations. Civil morning and evening twilight use solar zenith 96.0 degrees; sunrise and sunset use zenith 90.833 degrees. Quick checks evaluate window start `etd_utc - etd_before_min` against BCMT and ECET, and window end `etd_utc + etd_after_min` against sunset minus 30 min and ECET. Display strings round conservatively (`ceil` to whole minute for BCMT and sunrise, `floor` for sunset and ECET).

## Staleness and Reference Seed Validity

Every `Finding.stale_at` stores the earliest staleness deadline across its contributing inputs:

- METAR: `min(issued_at + 90 min, scheduled_close_utc)` for scheduled stations, or `issued_at + 90 min` for H24 stations (METARs already past `stale_at` at evaluation time are marked `stale`).
- TAF: `valid_to` (already expired when `now_utc >= valid_to`).
- Reference seed: `valid_to` at `23:59:59Z`, applied to seed-dependent checks (`crosswind`, `tailwind`, `daylight`).

For departure and quick-check aerodromes evaluated with `lead >= 2 h`, every `green` weather finding ends at `etd_utc - 2 h` at the latest, because from then on a current METAR is required ([`adr/0012-green-ends-two-hours-before-departure.md`](adr/0012-green-ends-two-hours-before-departure.md)). `stale_at` is then exactly that time, by which clients recognize the cause. Worse ratings, notes, daylight, destination and alternate aerodromes keep their `stale_at`.

If the flight UTC date falls outside `[valid_from, valid_to]` of the active reference seed, or if the seed is missing or disabled, `not_checked` records the gap. Seed-dependent checks (`crosswind`, `tailwind`, `daylight`) then cap at `purple` `incomplete` at best, while `red`, `amber` and non-seed weather checks remain unaffected.

When a departure window has already ended (`etd_utc + etd_after_min < now_utc`), `POST /api/flights` rejects the request with HTTP 422 on `etd_utc`. Refreshing an existing past-window flight via `POST /api/flights/{id}/refresh` records `departure window has already ended` (`stale`) in `not_checked` and caps every `green` finding along with `auto_direction` and `overall` at `purple` `incomplete`, while `red`, `amber`, `purple` `judgement` and `unknown` stand.

## Changed Profiles

A snapshot is rated with the personal minima and aircraft data of its time. Flight list and detail name in `changed_profiles` what differs from the latest snapshot ([`adr/0014-flight-answers-report-changed-profiles.md`](adr/0014-flight-answers-report-changed-profiles.md)), and clients do not show a `green` while the list is not empty.

- `personal_minima`: the hash of the current minima differs from the one in the snapshot, or minima exist now and the snapshot used the default values.
- `aircraft`: the hash or the `unverified` state of the current aircraft type or registration revision differs from the snapshot. It is never set without a registration. Deleted registrations and types are resolved as in a refresh.

Without a snapshot the list is empty.
