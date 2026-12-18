# Flight Briefing Backend

[![License](https://img.shields.io/github/license/muhlba91/flight-briefing-backend?style=for-the-badge)](LICENSE.md)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/muhlba91/flight-briefing-backend/badge?style=for-the-badge)](https://scorecard.dev/viewer/?uri=github.com/muhlba91/flight-briefing-backend)

This repository is for the backend of a briefing assistant for VFR (visual flight rules) flights. The frontend lives in [flight-briefing-frontend](https://github.com/muhlba91/flight-briefing-frontend).

> [!IMPORTANT]
> The tool is advisory only and never makes a go/no-go decision; that decision is always the pilot's.
> Official briefing sources (aeronautical information and meteorological services) remain mandatory.

> [!WARNING]
> This project is fully AI-generated: code and documentation are written by AI coding assistants. The maintainer reviews all changes except automated dependency updates.

---

## Status

The repository holds an application skeleton: a Go service with a health endpoint and Prometheus metrics. It has no login, database access or briefing function, and nothing is deployed or published. A PostgreSQL database is planned.

---

## Requirements

- [mise](https://mise.jdx.dev)

## Continuous Integration and Automations

- GitHub Actions: lints, tests and builds the code and the container image, checks the generated code, scans for secrets, vulnerabilities, licenses and security issues, and prepares releases
- Renovate Bot: updates Go modules, images, tools, hooks and actions

## Development

Tool versions (Go, golangci-lint, actionlint, hadolint, gitleaks, rumdl, Trivy, pre-commit, ShellCheck, Python) are managed with [mise](https://mise.jdx.dev): run `mise trust` and `mise install` once, then use `make check`, `make build` and `make run`. See `docs/development.md`.

---

## Contributing

See `CONTRIBUTING.md`.

## License

The project is licensed under AGPL-3.0, see `LICENSE.md`.
