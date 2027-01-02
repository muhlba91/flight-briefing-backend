# Maintenance

Three data files and one dev-only verification toolset govern briefing accuracy and local testing over time: the embedded rules file `internal/rules/limits.yaml`, the operator-supplied external reference seed YAML loaded into PostgreSQL, the synthetic development seed fixture `deploy/dev/seed-fixture.yaml`, and the METAR/TAF golden comparison tooling (`scripts/generate_mivek_golden.py` and `scripts/requirements-mivek.txt`). This guide covers every field, update cadence, hazard and safeguard for each.

## Embedded Limits (`internal/rules/limits.yaml`)

`internal/rules/limits.yaml` is embedded into the binary and acts as the single source of truth for all fixed legal, aircraft and safety red limits, default personal green limits, evaluation window defaults, station matching thresholds, METAR freshness rules and planned unchecked features. Every briefing snapshot records its `jurisdiction/version` and SHA-256 hash so past briefings remain auditable.

### Top-Level Fields

| Field | Required | Meaning |
| --- | --- | --- |
| `schema_version` | yes | Schema format version integer; must be `1` |
| `version` | yes | Strict semantic version string (`major.minor.patch`, for example `"1.0.0"`) recorded on snapshots |
| `jurisdiction` | yes | Two-letter uppercase ISO country code (currently `AT`) recorded on snapshots |
| `defaults` | yes | Global window, station selection, crosswind margin and freshness parameters |
| `checks` | yes | Exact set of the 10 active safety check definitions |
| `later_features` | yes | Non-empty deduplicated list of planned features reported under `not_checked` (`later_phase`) |

### `defaults` Fields

| Field | Unit | Meaning |
| --- | --- | --- |
| `etd_before_min` | min | Default minutes before ETD checked for quick checks and departures (`> 0` and `<= 1440`) |
| `etd_after_min` | min | Default minutes after ETD checked for quick checks and departures (`> 0` and `<= 1440`) |
| `eta_window_min` | min | Minutes either side of an arrival time rated at destination and alternate (`> 0` and `<= 1440`); a route with a longer departure window lists them as not rated for such a departure |
| `core_eta_window_min` | min | Minutes either side of an arrival time which form the core window (`> 0` and `<= eta_window_min`) |
| `reference_max_distance_nm` | NM | Maximum great-circle distance for classifying a station as `reference` (`> 0` and `<= 500`) |
| `reference_max_elev_diff_ft` | ft | Maximum absolute elevation difference for classifying a station as `reference` (`> 0` and `<= 20000`) |
| `aircraft_crosswind_red_margin_kt` | kt | Margin subtracted from POH maximum demonstrated crosswind for the red boundary (`> 0` and `<= 30`) |
| `metar_stale_after_min` | min | METAR age after which an observation is `stale` (`> 0` and `<= 1440`) |
| `taf_publication_delay_min` | min | Time after a listed TAF issue time by which that forecast is due (`> 0` and `<= 180`) |
| `shortly_after_window_min` | min | Minutes after a departure window in which a forecast `red` condition rates `amber` (`> 0` and `<= 180`) |

### `checks` Entry Fields

| Field | Required | Meaning |
| --- | --- | --- |
| `code` | yes | Stable check identifier (`ceiling`, `visibility`, `crosswind`, `tailwind`, `surface_wind`, `gust_spread`, `dewpoint_spread`, `thunderstorm`, `freezing_precip`, `daylight`) |
| `unit` | yes | Fixed per-check unit (`ft` for `ceiling`, `km` for `visibility`, `kt` for wind checks, `C` for `dewpoint_spread`, `min` for `daylight`, `categorical` for `thunderstorm` and `freezing_precip`) |
| `direction` | yes | Fixed per-check monotonicity (`higher_is_better`, `lower_is_better` or `categorical`) |
| `green_default` | numeric checks | Default personal `green` boundary (or fixed sunset margin for `daylight`); must fall within unit sanity bounds and be stricter than `red_limit` when both exist |
| `red_limit` | static red checks | Fixed legal, aircraft or safety `red` threshold within unit sanity bounds (required for `ceiling`, `visibility`, `tailwind`, `surface_wind` and `gust_spread`; forbidden on `crosswind`, `dewpoint_spread`, `thunderstorm`, `freezing_precip` and `daylight`) |
| `red_basis` | all except `dewpoint_spread` | Primary red basis (`legal`, `aircraft` or `safety`) |
| `secondary_red_basis` | optional | Secondary red basis (`legal`, `aircraft` or `safety`) |

### Upkeep and Safeguards

- **Who updates it and when:** a maintainer updates `internal/rules/limits.yaml` via pull request when national VFR regulations or safety defaults change, when a new check is added, or when a planned capability ships and leaves `later_features`.
- **Sources:** comments in the file cite the source of each legal limit and the edition checked. Read the current edition of the legal text before changing a limit, and update the comment with it.
- **What to watch out for:** loosening any `legal`, `aircraft` or `safety` red limit requires an explicit decision before editing the file. Bump `version` on every edit so snapshots distinguish rule revisions. Remove an entry from `later_features` in the same pull request that implements that feature. Never copy threshold numbers into Go code; engines, profile validation and new-user minima seeding read them exclusively from `*rules.Rules`.
- **What catches a mistake:** `rules.Load()` strictly validates the embedded file at startup (rejecting unknown keys, YAML aliases, non-semver versions, zero or out-of-range defaults, missing checks, mismatched per-check units or directions, out-of-bounds thresholds and `green_default` values looser than `red_limit`) and stops the server from starting on any error. `TestLimitsYAML_PinsLegalAircraftSafetyValuesToSpec` in `internal/rules/rules_test.go` pins every legal, aircraft and safety value so any accidental relaxation fails CI.

## External Reference Seed YAML

Operators supply the production reference seed YAML file out of band and load it into PostgreSQL with `flight-briefing-backend seed --file <path>` under `DB_OWNER_URL`. No national aeronautical authority data is committed to this repository or packaged into the container image.

### Top-Level Fields

| Field | Required | Meaning |
| --- | --- | --- |
| `source` | yes | Must be `"seed"` |
| `status` | yes | Must be exactly `verified`; any other value, a YAML boolean or a missing field refuses the file |
| `origin` | no | Defaults to `"seed"`; must be `"seed"` when provided |
| `airac_edition` | yes | Edition identifier stored on `reference.reference_version` and cited by snapshots (for example `"261225"` or `"261225-r2"`) |
| `edition_valid_from` | yes | Inclusive UTC start date (`YYYY-MM-DD`) of the edition |
| `edition_valid_to` | yes | Inclusive UTC end date (`YYYY-MM-DD`) of the edition (`>= edition_valid_from`) |
| `aerodromes` | yes | Non-empty list of aerodrome records |
| `runways` | yes | Non-empty list of runway end records |
| `stations` | yes | Non-empty list of weather station records |
| `station_pins` | yes | Non-empty list of default aerodrome-to-station pin records |
| `attribution` | no | Origin of the data, shown to users: `name` of 1 to 128 characters without control characters and `url`, an `https://` address with a host, without user info, spaces or control characters, of at most 2048 bytes; both or none |

For an Austrian seed compiled from the eAIP:

```yaml
attribution:
  name: Austrian eAIP
  url: https://eaip.austrocontrol.at/
```

The attribution is not part of the content hash. Loading the cited edition again adds or corrects it, also for earlier briefings which cite it, without a new edition and without marking a flight as changed. Loading the file without the key clears it. This applies to the current edition: to correct an earlier one, [roll back](#seed-immutability-and-rollback) to it with `--allow-older` and then load the current edition again, with `--allow-older` if both start on the same date.

### Section Fields

#### `aerodromes[]`

| Field | Required | Format and constraints |
| --- | --- | --- |
| `icao` | yes | Unique 4-character uppercase alphanumeric identifier |
| `name` | yes | Non-empty aerodrome name |
| `country` | yes | 2-letter uppercase ISO country code (`^[A-Z]{2}$`) |
| `ad_category` | yes | `PRI`, `SRY` or `MIL` |
| `lat`, `lon`, `elevation_ft` | yes | Finite numbers; `lat` in -90 to 90, `lon` in -180 to 180 |
| `own_metar`, `own_taf` | yes | Explicit boolean flags |
| `mag_var_deg`, `mag_var_year` | no | Published magnetic variation (defaults to 5.0 degrees when omitted for heading checks) and year |
| `primary_freq_mhz`, `primary_ats_callsign`, `ats_remarks` | no | VHF frequency in 118.000 to 136.995 MHz with 2 or 3 decimal places, clean ATS callsign without frequencies or secondary facility slashes, and optional remarks |
| `fuel_grades[]`, `chart_ref` | no | Available fuel grades and chart reference |

#### `runways[]`

| Field | Required | Format and constraints |
| --- | --- | --- |
| `aerodrome_icao` | yes | Must reference an entry in `aerodromes` |
| `designator` | yes | Unique per `(aerodrome_icao, designator, usage)`; `01` to `36` with optional `L`, `C` or `R` for `normal` runways |
| `status` | yes | `open` or `closed_permanently` |
| `usage` | yes | `normal` or `glider_only` |
| `surface` | yes | Non-empty runway surface name |
| `true_heading`, `heading_source` | for `normal` | Required for all `normal` runways regardless of status; `true_heading` in 0 to 360, `heading_source` in `published`, `chart` or `estimated` |
| `length_m`, `width_m` | for `normal` | Positive meters; required for all `normal` runways regardless of status |
| `displaced_threshold_m`, `threshold_elevation_ft` | no | Non-negative displaced threshold meters and optional threshold elevation |
| `has_declared_distances`, `declared_distances_m` | no | `has_declared_distances` must match whether `declared_distances_m` is non-null; when present, positive `tora` and `lda` are required and optional `toda` and `asda` must be positive |
| `remarks` | no | Free-text runway remarks |

#### `stations[]`

| Field | Required | Format and constraints |
| --- | --- | --- |
| `icao` | yes | Unique 4-character uppercase alphanumeric identifier which starts with a letter |
| `name`, `country` | yes | Non-empty station name and 2-letter uppercase ISO country code (`^[A-Z]{2}$`) |
| `lat`, `lon`, `elevation_ft` | yes | Finite coordinates and station elevation |
| `reports[]` | yes | Non-empty deduplicated subset of `metar`, `taf` and `speci` |
| `hours` | no | Typed object with `metar` and/or `taf` sections (unknown keys rejected); `winter_utc` and `summer_utc` accept `H24`, `PPR` or `<start>-<end>` using `HH:MM`, `BCMT`, `SR`, `SS` or `ECET`; `interval_min` in 1 to 1440; `winter_periods_utc` entries as 4-digit strings; `taf.issue_utc` and `taf.issue_summer_utc` list the routine TAF issue times, unique and ascending: `"HHMM"` for every day, or `{at: "HHMM", days: mon_fri, public_holidays: false}` with either or both further keys. `days: mon_fri` means Monday to Friday. `public_holidays: false` means not on public holidays and needs a `country` with a calendar, see [`rules.md`](rules.md#days-without-a-forecast) |
| `taf_validity_h` | no | Positive standard TAF validity length in hours |

#### `station_pins[]`

| Field | Required | Format and constraints |
| --- | --- | --- |
| `aerodrome_icao` | yes | Must reference an entry in `aerodromes` |
| `station_icao` | yes | Must reference an entry in `stations`; `(aerodrome_icao, station_icao)` must be unique |
| `role` | yes | `own`, `reference` or `taf` |
| `note` | no | Optional pin note |

The default pins are read live from the current version of an enabled seed, so a changed pin reaches every user with the next load. A user's own pins for an aerodrome replace the defaults of that aerodrome. A disabled seed gives no defaults.

### Sourcing and Verifying Seed Values

Operators compile the external seed file from the national eAIP for their tracked aerodromes only and verify each edition before loading it:

- **Section mapping:** take aerodrome reference point coordinates, elevation and magnetic variation from eAIP AD 2.2; runway physical characteristics, published true bearings, displaced thresholds and permanent closures from AD 2.12 (including continuation remarks); declared distances from AD 2.13; primary ATS callsign and frequency from AD 2.18; local restrictions and glider strips from AD 2.20 to AD 2.23; and inspect the published Aerodrome Chart (`AD 2 MAP 1-1`) visually because charts often have no extractable text layer.
- **Heading fallback and tolerances:** record `true_heading` in degrees true using `published` (AD 2.12 true bearing) first, then `chart` (Aerodrome Chart magnetic bearing plus published magnetic variation), and only otherwise `estimated` (`designator * 10 + mag_var`, using the aerodrome's `mag_var_deg` when present and defaulting `mag_var` to 5.0 degrees for Austria when `mag_var_deg` is omitted). `internal/db/seed.go` enforces that `published` and `chart` headings stay within 7 degrees of `designator * 10 + mag_var`, `estimated` headings match `designator * 10 + mag_var` within 0.01 degrees, and opposite `normal` ends stay within 0.15 degrees of 180 degrees. At briefing time, `internal/crosswind` reads the stored `true_heading` from the seed (it does not recompute it) and widens the wind sweep by +/-7 degrees around it whenever `heading_source` is `estimated`.
- **Per-edition diffing:** on each new eAIP edition, compare the chart lists (detecting new or removed charts) and the AD 2 text files; compare the `MAP 1-1` charts by page image and the other charts by name only; visually inspect every changed chart and page before loading.
- **When to reuse an edition:** reuse the same `airac_edition` and extend `edition_valid_to` when text, chart list and `MAP 1-1` page images are unchanged for every tracked aerodrome. A changed `MAP 1-1` chart also allows it when it was checked by eye and affects no rating-relevant seeded value.

### Seed Immutability and Rollback

Every briefing snapshot pins the active reference seed in `app.snapshot_reference` (`kind = 'reference'`, `ref_id = reference_version.id`, `label = edition`, `hash = reference_version.hash`, indexed by `idx_snapshot_reference_ref_id`) so historical ratings remain linked to the exact aerodrome, runway and station data used to compute them.

- **Cited-edition immutability:** once any briefing snapshot cites a `reference.reference_version` row, changing aerodrome, runway, station or pin content or `edition_valid_from` under the same `airac_edition` fails with `ErrSeedEditionImmutable`. Uncited editions upsert idempotently, and historical `reference_version` rows stay in PostgreSQL across AIRAC updates.
- **Canonical content hash:** `reference_version.hash` is a canonical SHA-256 digest of the seed content that excludes `edition_valid_to` and `attribution`. After upgrading an existing database to canonical content hashing, run `flight-briefing-backend seed --file <path>` once before the first quick check so the stored hash matches the canonical digest.
- **In-place `edition_valid_to` updates and concurrency:** extending or shortening `edition_valid_to` on a cited edition is permitted in place because the canonical content hash excludes `edition_valid_to`. `seed` runs under an exclusive PostgreSQL transaction advisory lock (`pg_advisory_xact_lock`), while briefing snapshot persistence acquires `pg_advisory_xact_lock_shared` and verifies `enabled`, `status`, `current_version_id`, `hash` and `valid_to` before inserting `app.snapshot_reference`. A briefing job observing edition, hash or `valid_to` drift writes no snapshot and is queued again with the current seed state. When no attempt is left, it fails with `inputs_changed`.
- **Fixing a cited edition (`-r2`):** to publish a data correction for an edition already cited by snapshots, bump `airac_edition` to a new identifier such as `<edition>-r2` and re-run `flight-briefing-backend seed --file <path>`. The revision is the number after a final `-r`, 1 without one.
- **Rolling back (`--allow-older`):** by default, loading refuses a seed with an earlier `edition_valid_from` than the current edition and, with the same date, a lower revision of the same name or another edition which was loaded before. Pass `--allow-older` (or `SEED_ALLOW_OLDER=true`) only for an intentional rollback. To roll forward again to an edition with the same date, pass `--allow-older` again, as that edition was loaded before.
- **Before rolling back the binary:** a binary which does not know `days` or `public_holidays` drops such issue times of a loaded seed, so ratings end later. Before the rollback, load an edition without `days` and `public_holidays`, with `--allow-older` when it is older than the current one.

### Checking a Seed File

`flight-briefing-backend seed --check --file <path>` shows what a load of the file would change and writes nothing. It runs in a PostgreSQL `READ ONLY` transaction without the seed advisory lock and refuses what a load refuses, `--allow-older` included.

The report on stdout names the edition and validity dates of the file, with those in use where they differ, a changed `attribution` and every added, removed and changed aerodrome, runway, station and default station pin of the current version, changed ones with their field names. It also reports what a load changes in the source manifest, which a load sets to `enabled`, mode `manual`, status `ok` and no error. The order of `reports` and `fuel_grades` is not compared. Records are matched by ICAO code, for runways also by designator and usage and for pins by aerodrome and station, so a new key shows as removed and added. Logs and refusals go to stderr.

```bash
DB_OWNER_URL=<url> flight-briefing-backend seed --check --file <path>
```

### Upkeep and Safeguards

- **Who updates it and when:** the operator updates and loads a new seed file on every 28-day AIRAC cycle or whenever an aerodrome, runway or station changes. Expiry is judged per flight by comparing the UTC days of the checked windows against `[edition_valid_from, edition_valid_to]`; a day outside that range degrades `crosswind`, `tailwind`, `daylight` and non-own `ceiling` to `purple` `incomplete` without blocking briefings.
- **What to watch out for:**
  - Never commit real national AIP data into the public repository.
  - Follow [Seed Immutability and Rollback](#seed-immutability-and-rollback) before editing a cited edition or rolling back to an older edition.
- **What catches a mistake:** `flight-briefing-backend seed --file <path>` validates the YAML before writing anything inside an exclusive transaction advisory lock. It rejects a `status` other than `verified`, `!!binary` values, NUL characters in texts, integers outside the 32-bit range, an edition or runway designator longer than 64 bytes, unknown keys at every level (including `hours`), YAML aliases, files over 4 MiB, invalid country codes, missing `own_metar` or `own_taf` flags, malformed or out-of-band VHF frequencies, unclean ATS callsigns, invalid or empty `reports`, malformed `hours` schedules or intervals, non-finite or out-of-range coordinates, invalid runway designators, headings outside the 7-degree designator or 0.15-degree reciprocal tolerances, inconsistent declared distances, duplicate aerodromes, stations, runways or pins, missing cross-references, cited edition content mutations and unintended rollbacks.

## Public Holidays

The public holidays come from [`github.com/rickar/cal/v2`](https://github.com/rickar/cal), for the countries in `internal/weather/holidays.go`.

- **Who updates it and when:** Renovate merges patch and minor updates of the library, which carry changes of holiday law, by itself. A maintainer reads the release notes afterwards for the listed countries.
- **What to watch out for:** a holiday which the library lists but which became a working day drops a forecast which is issued. The library's list counts as given, without corrections of our own. A missing holiday only expects a forecast which does not come, such as Hungary's 24 December, which v2.1.38 lacks.
- **What catches a mistake:** the seed check refuses `public_holidays: false` for a country without a calendar, and the holiday tests in `internal/weather` pin the 2027 holidays of each country. Only the maintainer catches a change of law which the library lacks.

## Synthetic Development Fixture (`deploy/dev/seed-fixture.yaml`)

`deploy/dev/seed-fixture.yaml` provides an invented dataset of three aerodromes (`LZZ1` to `LZZ3`) and four weather stations using the exact seed schema above. It is used by local `make run` development, `podman compose --profile container` smoke tests and PostgreSQL integration tests. Its validity window starts on `2026-12-25` and ends on `2999-12-31` (until 23:59:59 UTC), so local runs with flight dates before `2026-12-25` show the seed as not yet effective. A test which needs an expired seed sets its own dates.

### Upkeep and Safeguards

- **Who updates it and when:** a maintainer updates fixture fields whenever the seed schema adds required columns or validation rules.
- **What to watch out for:** keep every ICAO code (`LZZ*`), aerodrome name, coordinate, frequency and station synthetic. Do not copy real aerodrome entries into the fixture. When shifting `edition_valid_from` or `edition_valid_to`, check date-pinned integration tests in `internal/db` and `internal/api`.
- **What catches a mistake:** `internal/db` seed tests, `internal/api` flight integration tests and the CI `Container Build` job all load `deploy/dev/seed-fixture.yaml` through the real `seed` loader and fail on any schema or invariant violation. `TestCanonicalSeedHash_MatchesPinnedFixtureDigest` in `internal/db/seed_test.go` pins the canonical SHA-256 digest of `deploy/dev/seed-fixture.yaml` so accidental serialization changes fail CI.

## METAR/TAF Golden Comparison Tooling (`scripts/generate_mivek_golden.py`, `scripts/requirements-mivek.txt`)

`scripts/generate_mivek_golden.py` runs the dev-only Python reference parser `metar-taf-parser-mivek` (pinned in `scripts/requirements-mivek.txt`) against `internal/weather/testdata/mivek_fixtures.json` and writes normalized expectations to `internal/weather/testdata/mivek_golden.json`. Neither script nor dependency is imported at runtime or packaged into the container image.

### Upkeep and Safeguards

- **Who updates it and when:** Renovate tracks `scripts/requirements-mivek.txt` via the `pip_requirements` manager in `renovate.json`. A maintainer re-runs `scripts/generate_mivek_golden.py` in a temporary Python virtual environment whenever adding new METAR or TAF fixtures to `internal/weather/testdata/mivek_fixtures.json` or accepting an upgraded `metar-taf-parser-mivek` release.
- **What to watch out for:** keep `metar-taf-parser-mivek` pinned to an exact version (`==`) in `scripts/requirements-mivek.txt`, never add it to the runtime image, and inspect every diff in `internal/weather/testdata/mivek_golden.json` so upstream reference parser quirks are not mistaken for bugs in the Go parser.
- **What catches a mistake:** `TestMivekGolden_MetarComparison` and `TestMivekGolden_TafComparison` in `internal/weather/mivek_golden_test.go` compare the Go parser against the committed `mivek_fixtures.json` and `mivek_golden.json` in CI and fail on any unexpected divergence.
