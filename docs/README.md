# Documentation

- `architecture.md`: how the service is built, its data model and its security controls
- `development.md`: tool setup, local PostgreSQL and Dex setup, checks and releases
- `adr/`: architecture decision records, one file per decision
  - `adr/0001-go-with-echo.md`: Go binary with Echo v5
  - `adr/0002-rest-from-an-openapi-contract.md`: REST API generated from OpenAPI
  - `adr/0003-postgresql-migrations-and-sqlc.md`: PostgreSQL 19, embedded migrations and `sqlc`
  - `adr/0004-generic-oidc-and-sessions.md`: generic OIDC PKCE and server-side sessions
