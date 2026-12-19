# Development

[mise](https://mise.jdx.dev) installs the tools pinned in `mise.toml`. Set up once:

```bash
# install the pinned tools
mise trust
mise install
# install the commit hooks
pre-commit install
```

## Run

```bash
# serve on :8080 (API) and :9090 (health and metrics)
make run
# list the flags
go run ./cmd/flight-briefing-backend serve --help
```

A flag takes precedence over its environment variable; an empty variable counts as unset.

| Flag | Environment variable | Default |
| --- | --- | --- |
| `--api-address` | `API_ADDRESS` | `:8080` |
| `--internal-address` | `INTERNAL_ADDRESS` | `:9090` |

### Containers

`compose.yaml` runs the backend and PostgreSQL with [Podman](https://podman.io) for local development; the ports are bound to the loopback interface. The backend does not use the database yet.

```bash
# build and start
podman compose up --build
# stop and remove the containers, network and volume
podman compose down --volumes
```

**Attention**: `podman compose` needs a compose provider such as `podman-compose`, and on macOS a started Podman machine.

## Build and Generate

```bash
# binary in bin/
make build
# remove the build and test output
make clean
# server code from api/openapi.yaml
make generate
```

## Checks

```bash
# linters, tests, govulncheck, generated code, Trivy scan and secret scan
make check
# every hook on every file
pre-commit run --all-files
```

`make help` lists all targets. [Conform](https://github.com/siderolabs/conform) checks commit messages in the `commit-msg` hook and on pull requests.

`make scan` and the `Trivy` job run [Trivy](https://trivy.dev): they fail on a known vulnerability of any severity, unknown included, on a license missing from the allow list in `trivy.yaml` and on a third-party component without a license in the CycloneDX SBOM. `make scan` writes the SBOM to `bin/`, the job uploads it as a workflow artifact. The license check needs `jq`. The `Container Build` job builds the image with Buildx, scans it with Trivy (uploading SARIF and failing on any known vulnerability) and smoke-tests `/api/health` and `/healthz`.

## Releases

[release-please](https://github.com/googleapis/release-please) keeps a release pull request against `main`; merging it tags the release and updates `CHANGELOG.md`. No container images are published and nothing is deployed.
