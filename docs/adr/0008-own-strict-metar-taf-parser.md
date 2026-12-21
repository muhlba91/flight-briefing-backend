# 8. Own Strict METAR and TAF Parser

Accepted, 2026-12-20

## Context

Safety evaluation must never rate a weather check `green` when a METAR or TAF contains an unfamiliar hazard token, a malformed change group, an out-of-validity TAF segment or contradictory tokens. Evaluated third-party aviation weather parsers either drop unrecognized tokens silently or distort malformed change groups.

## Decision

The backend implements its own strict, pre-`RMK` token-coverage METAR and TAF parser in `internal/weather`. Every token before `RMK` must match the ICAO report grammar; any unrecognized token is recorded in `UnrecognizedTokens`, emits an `unknown_group` entry in `not_checked` and bars `green` (`purple` `incomplete` at best) while keeping parsed `red` and `amber` hazards active.

TAF change groups falling outside `[ValidFromUTC, ValidToUTC]` set `HasOutOfValidityGroup`, record an `out_of_validity` diagnostic and bar `green`. Contradictory or repeated groups (such as low visibility followed by `CAVOK`, or strong wind followed by calm wind) keep the worse hazard and record a `conflict` diagnostic. Partial slash tokens that still carry a hazard (such as `///025CB`, `///35G48KT` and `240//G48KT`) preserve the hazard while marking the missing field unknown. Both parsers run under Go fuzz tests covering full reports and mid-report mutations, and a dev-only script (`scripts/generate_mivek_golden.py`) generates offline golden comparison fixtures from `metar-taf-parser-mivek` 1.13.1 for parity tests.

## Alternatives

- **`metar-taf-parser-mivek` (Python):** pure Python with structured METAR trends and TAF change groups, but silently drops unrecognized tokens and mistyped change groups (such as `TEMP0`) without error, and requires a second runtime outside the single Go binary (see [ADR 1](0001-go-with-echo.md)). It was the close second and is kept offline for golden comparison tests.
- **`avwx-engine` (Python):** exposes unparsed tokens in `other`, but promotes mistyped change groups to prevailing `FROM` lines, types bare `PROBxx` groups as `FROM`, leaves directional visibility and METAR trends unstructured, and pulls in extra runtime dependencies plus a bundled station database.
- **Existing Go libraries (`urkk/metar`, `elara6331/taf`, `mvrak/GoMETAR`):** no maintained permissive Go parser with full TAF change groups was found (`urkk/metar` had its last push in 2019, `elara6331/taf` is GPL-3.0 with 2 stars and TAF-only, and `mvrak/GoMETAR` is incomplete).
- **NOAA AWC decoded JSON responses:** avoid text parsing, but discard unknown raw groups, mask conflicting tokens and omit the verbatim raw report required next to each summary.

## Consequences

- Unfamiliar regional weather tokens increment `weather_parse_unknown_tokens_total` and cap affected checks at `purple` (`incomplete`) until the grammar explicitly handles them.
- All weather parsing rules, edge-case fixes and fuzz corpora live in `internal/weather` with zero third-party runtime parser dependencies, cross-checked offline against `metar-taf-parser-mivek` 1.13.1 golden files.
