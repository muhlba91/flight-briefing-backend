# Development

Tool versions (Python, pre-commit, rumdl, actionlint, ShellCheck, gitleaks) are managed with [mise](https://mise.jdx.dev). Set up once:

```bash
# install the pinned tools
mise trust
mise install
# install the commit hooks
pre-commit install
```

## Checks

```bash
# linters and secret scan
make check
# every hook on every file
pre-commit run --all-files
```

`make help` lists all targets. [Conform](https://github.com/siderolabs/conform) checks commit messages in the `commit-msg` hook and on pull requests.

## Releases

[release-please](https://github.com/googleapis/release-please) keeps a release pull request against `main`; merging it tags the release and updates `CHANGELOG.md`. No containers are published and nothing is deployed.
