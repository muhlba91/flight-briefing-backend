# Flight Briefing Backend

[![License](https://img.shields.io/github/license/muhlba91/flight-briefing-backend?style=for-the-badge)](LICENSE.md)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/muhlba91/flight-briefing-backend/badge?style=for-the-badge)](https://scorecard.dev/viewer/?uri=github.com/muhlba91/flight-briefing-backend)

This repository is for the backend of a briefing assistant for VFR (visual flight rules) flights. The frontend lives in [flight-briefing-frontend](https://github.com/muhlba91/flight-briefing-frontend).

> [!IMPORTANT]
> Advisory only. Does not replace the official, legally required briefing. Never a go/no-go decision; the pilot-in-command is responsible.

> [!WARNING]
> This project is AI-generated: AI coding assistants write the code and documentation. Automated checks and AI reviewers examine the changes. The maintainer checks them selectively but **does not review every line or file**, and automated dependency updates are not reviewed. Do not assume a human has verified any particular part.

---

## Status

The service implements the platform foundation and briefings: a Go service with `migrate`, `seed` and `serve` subcommands, PostgreSQL 19 storage with embedded SQL migrations and `sqlc` queries, a reference seed loader with cited-edition immutability and a synthetic development fixture, generic OIDC PKCE login with server-side sessions and CSRF protection, user settings, station pins, revisioned pilot, personal minima and aircraft profiles with YAML/JSON import and confirmation, single-station NOAA AWC METAR/TAF ingestion and strict parsing, deterministic weather, runway crosswind and solar daylight evaluation, endpoints for quick-check flights and immutable snapshots, with briefings run by background jobs that clients can list, poll and cancel, route flights from SkyDemon files which rate departure, destination and alternate, changes of name, description, departure time, aircraft, alternate and cruise settings, preferred cruise settings per aircraft, a preview of SkyDemon routes with distances and still air times, the named data sources of each briefing and public operator details. Winds aloft, fuel planning, weight and balance, airspace/terrain and NOTAM checks are planned. Nothing is deployed or published.

---

## Intended Use

Flight Briefing is intended for personal, non-commercial use; this does not change or restrict the AGPL-3.0 license.

## Data Sources

The project is not affiliated with or endorsed by these providers.

| Data | Source | Terms |
| --- | --- | --- |
| METAR and TAF | [NOAA Aviation Weather Center](https://aviationweather.gov/) | [disclaimer](https://www.weather.gov/disclaimer), [API rules](https://aviationweather.gov/data/api/) |
| Aerodromes, runways, stations | a file prepared by the operator and not part of the repository; for Austria compiled from the [electronic Aeronautical Information Publication (eAIP)](https://eaip.austrocontrol.at/) | on the same page; commercial use needs prior written consent |
| Public holidays | [rickar/cal](https://github.com/rickar/cal), a Go library compiled into the server | [BSD-3-Clause](THIRD_PARTY_NOTICES.md) |
| Legal limits | [Standardised European Rules of the Air (SERA), Regulation (EU) No 923/2012](https://eur-lex.europa.eu/eli/reg_impl/2012/923/oj), and the eAIP, ENR 1.2 | on the same pages |

## Route Import

Route flights use files exported from [SkyDemon](https://www.skydemon.aero/) and uploaded by the user: the `.gpx` file gives the route, and the optional `.flightplan` file pre-fills aircraft, departure time and alternate. The app does not connect to SkyDemon or fetch anything from it. SkyDemon's [subscription terms](https://www.skydemon.aero/Store/subscriptionterms_1.htm) apply to the exported files.

---

## Requirements

- [mise](https://mise.jdx.dev)

## Continuous Integration and Automations

- GitHub Actions: lints, tests (against PostgreSQL 19 and Dex) and builds the code and the container image, checks the generated code, scans for secrets, vulnerabilities, licenses and security issues and prepares releases
- Renovate Bot: updates Go modules, images, tools, hooks and actions

## Development

Tool versions (Go, sqlc, golangci-lint, actionlint, hadolint, gitleaks, rumdl, ShellCheck, Trivy, pre-commit, Python) are managed with mise: run `mise trust` and `mise install` once, then use `make check`, `make build` and `make run`. See `docs/development.md`.

---

## Contributing

See `CONTRIBUTING.md`.

## License

The project is licensed under AGPL-3.0, see `LICENSE.md`.
