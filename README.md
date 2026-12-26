# Flight Briefing Backend

[![License](https://img.shields.io/github/license/muhlba91/flight-briefing-backend?style=for-the-badge)](LICENSE.md)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/muhlba91/flight-briefing-backend/badge?style=for-the-badge)](https://scorecard.dev/viewer/?uri=github.com/muhlba91/flight-briefing-backend)

This repository is for the backend of a briefing assistant for VFR (visual flight rules) flights. The frontend lives in [flight-briefing-frontend](https://github.com/muhlba91/flight-briefing-frontend).

> [!IMPORTANT]
> The tool is advisory only and never makes a go/no-go decision; that decision is always the pilot's.
> Official briefing sources (aeronautical information and meteorological services) remain mandatory.

> [!WARNING]
> This project is AI-generated: AI coding assistants write the code and documentation. Automated checks and AI reviewers examine the changes. The maintainer checks them selectively but **does not review every line or file**, and automated dependency updates are not reviewed. Do not assume a human has verified any particular part.

---

## Status

The service implements the platform foundation and briefings: a Go service with `migrate`, `seed` and `serve` subcommands, PostgreSQL 19 storage with embedded SQL migrations and `sqlc` queries, a reference seed loader with cited-edition immutability and a synthetic development fixture, generic OIDC PKCE login with server-side sessions and CSRF protection, user settings, station pins, revisioned pilot, personal minima and aircraft profiles with YAML/JSON import and confirmation, single-station NOAA AWC METAR/TAF ingestion and strict parsing, deterministic weather, runway crosswind and solar daylight evaluation, endpoints for quick-check flights and immutable snapshots, with briefings run by background jobs that clients can list, poll and cancel, route flights from SkyDemon files which rate departure, destination and alternate, changes of name, description, departure time, aircraft and alternate, and a preview of SkyDemon routes with distances and still air times. Winds aloft, fuel planning, weight and balance, airspace/terrain and NOTAM checks are planned. Nothing is deployed or published.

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
