# 2. REST from an OpenAPI Contract

Accepted, 2026-12-18

## Context

The backend and the frontend live in two repositories and need one definition of the API. The API has one client, which reads data on request and keeps it for offline use.

## Decision

The API is REST. `api/openapi.yaml` in this repository is written by hand and is the source; server and client code are generated from it.

## Alternatives

- **GraphQL:** its flexible queries bring little for one client, and its responses are harder to cache offline.
- **Connect or gRPC:** fits several services, streaming or a native app, none of which exist.
- **Contract generated from Go code:** makes the implementation the source instead of the contract.

## Consequences

- An API change starts in `api/openapi.yaml`, and CI fails when the generated server code is not current.
- The frontend keeps a copy of the contract. Nothing compares the two automatically.

## More Information

A split into several services, a need for two-way streaming or a native app would reopen this decision. Server-sent events cover one-way live updates.
