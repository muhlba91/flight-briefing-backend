# 11. Refresh-Only Deduplication and Server-Side Refresh Failure

Accepted, 2026-12-23

## Context

[ADR 9](0009-asynchronous-briefing-execution.md) and [ADR 10](0010-briefing-job-lifecycle-extensions-and-route-contracts.md) decide the asynchronous briefing execution. Building the endpoints showed that some of their details are unnecessary, or leave a gap when a client reloads or answers arrive late. Nothing is deployed yet, so no old client or server has to be supported.

## Decision

This record replaces only the following points. Everything else in ADR 9 and ADR 10 stays valid.

- **202 only:** create and refresh answer 202. Clients need not accept 200, and backend and frontend change together.
- **Only refreshes are deduplicated:** a refresh returns the active job of its flight with `already_running: true`. Each create request makes its own flight, also with the same inputs.
- **Stations are selected when a run starts,** not when it is queued, so that a run uses the current station data.
- **The refresh cooldown follows only a successful run.** After a failed, expired or canceled run a refresh is possible at once.
- **The server reports a failed refresh:** `refresh_failed` is true after a failed or expired refresh until a run succeeds, and cleanup keeps that job until then. A client which reloads therefore does not show the previous `green` as confirmed.
- **Answers are ordered:** list, detail and status carry the per-flight sequence as `briefing_sequence`. Of two answers about a flight, the one with the lower value is outdated.

## Alternatives

- **Accept 200 and 202:** helps only while old and new versions run side by side, and leaves a second path to test.
- **Deduplicate creates by their inputs:** two flights with the same inputs can be intended, and an unwanted one can be deleted.
- **Keep refresh failures only in the client (close second):** needs no new field, but a reload or a second device would show `green` again.
- **Order answers by request time in the client:** needs no new field, but the order of requests does not prove the order of the data.

## Consequences

- A client can tell outdated answers and failed refreshes from the response alone.
- A create that is sent twice makes two flights.
- A refresh rejected with 503 creates no job, so only the client that sent it knows of the failure.

## More Information

- Frontend companion record: `flight-briefing-frontend/docs/adr/0007-one-request-timeout-and-server-reported-refresh-failure.md`
