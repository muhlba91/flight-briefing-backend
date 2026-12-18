# Contribution Guidelines

## Contributor License Agreement

Contributors sign the Contributor License Agreement (CLA) through [CLA assistant](https://cla-assistant.io), which asks for it on the pull request.

## Checks

Install the hooks with `pre-commit install` (setup in `docs/development.md`) and run `make check` before opening a pull request.

Pull requests run these checks:

- commit messages (conform)
- Go lint, unit tests and build
- Containerfile (hadolint) and container build
- generated code is current
- vulnerabilities (govulncheck, Trivy) and licenses (Trivy)
- Markdown (rumdl)
- workflows (actionlint) and code (CodeQL)
- secrets (gitleaks)
- dependency review

Release pull requests from release-please do not run these checks automatically.

## Pull Requests and Commits

- Branch from `main` and open a pull request; pull requests are rebase merged.
- Keep one logical change per commit: every commit lands on `main`.
- Write commits as [Conventional Commits](https://www.conventionalcommits.org): lowercase imperative, 3 to 6 words (100 characters at most), no trailing period, no body.
- Use no scope except `ci`, `deps` and `release`.
