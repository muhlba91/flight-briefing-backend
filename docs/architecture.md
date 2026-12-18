# Architecture

The backend is one Go binary. Its only command is `serve`.

## Overview

Solid lines exist today; dashed lines are planned.

```mermaid
flowchart LR
    pilot([Pilot's browser])
    web["Frontend<br/>React app, served by Caddy"]
    idp["Identity provider<br/>OpenID Connect"]
    sources["Weather and aviation data sources"]
    prom["Prometheus"]

    subgraph backend["Backend (one binary)"]
        api["API listener :8080"]
        internal["Internal listener :9090<br/>/healthz, /metrics"]
        jobs["Background jobs"]
    end

    db[("PostgreSQL")]

    pilot -->|loads the app| web
    pilot -->|/api| api
    prom -.->|scrapes| internal
    pilot -.->|logs in| idp
    api -.-> idp
    api -.-> db
    jobs -.-> db
    jobs -.-> sources
```

In local development the frontend's dev and preview servers forward `/api` to the backend.

## Ports

| Listener | Default | Paths | Exposure |
| --- | --- | --- | --- |
| API | `:8080` | `/api/health` | public |
| Internal | `:9090` | `/healthz`, `/metrics` | never public |

Health probes and metric scrapes stay on the internal port, so that exposing the API does not expose them.

## Packages

```mermaid
flowchart TD
    main["cmd/flight-briefing-backend"] --> configuration["internal/configuration"]
    main --> logging["internal/logging"]
    main --> transport["internal/transport"]
    transport --> api["internal/api"]
    transport --> logging
    contract["api/openapi.yaml"] -.->|make generate| api
```

- `cmd/flight-briefing-backend`: entry point, signal handling
- `internal/configuration`: command line and environment variables, parsed by [kong](https://github.com/alecthomas/kong)
- `internal/logging`: JSON logger and log keys
- `internal/api`: server code generated from `api/openapi.yaml` and its implementation
- `internal/transport`: [Echo](https://echo.labstack.com) servers, middleware, error handler, graceful shutdown

## Requests

- [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) generates a strict server from the contract: handlers take and return typed values.
- Each API request gets an ID in `X-Request-Id`. A client value of up to 64 letters, digits, `.`, `_` or `-` is kept. Handlers read it from the request context with `logging.RequestID`.
- One `log/slog` JSON line per API request holds the ID, method, path, route, status, latency and error; the query string is not logged. The internal port logs failures only. A status of 500 or above is logged as an error.
- API error responses carry the HTTP status text only, and a failed `/metrics` scrape answers with a fixed message; the error and a panic stack go to the log.
- Request bodies are limited to 1 MiB.
- [Prometheus](https://prometheus.io) metrics: `http_requests_total` by method, route and status, `http_request_duration_seconds` by method and route, plus Go and process metrics.

On SIGINT or SIGTERM both servers stop accepting connections and wait up to 10 s for running requests.
