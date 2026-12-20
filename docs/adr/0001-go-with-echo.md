# 1. Go with Echo

Accepted, 2026-12-18

## Context

One service answers the API and will also load weather and aviation data. Both need the same data types and validation: two copies in two languages could drift apart, which is a safety risk for airspace checks.

## Decision

The backend is one Go binary for the API and data loading. [Echo](https://echo.labstack.com) v5 is the HTTP framework.

## Alternatives

- **Python:** has more ready-made libraries for weather and geodata, but a second runtime next to Go would duplicate the data model.
- **chi:** plain `net/http` and no dependencies, and its logging middleware is part of chi, but rate limiting comes from a separate module and it has no central error handler. It was the close second.
- **`net/http` `ServeMux`:** has no route groups or middleware chain.
- **Gin:** has more dependencies and its own handler types.
- **Fiber:** is not based on `net/http`.

## Consequences

- Parsers without a maintained Go library, such as METAR and TAF, are written and tested in this project.
- Echo minor releases can change behavior: read the changelog before each update.
- API handlers are generated with typed requests and responses and do not depend on Echo. Middleware, error handling and routes outside the contract do.
