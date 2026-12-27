# 19. Default Station Pins Are Read Live

Accepted, 2026-12-27

## Context

The default station pins of the reference seed are copied to each user, at the first login or by `seed` for users without pins. A changed default never reaches a user who has a copy.

## Decision

A view holds the pins: per aerodrome the own pins of a user, otherwise the defaults of the current version of an enabled seed. Nothing copies defaults, and the migration deletes the stored rows, none of which was made by a user.

Migration 0009 is a one-off exception to the rule of [ADR 3](0003-postgresql-migrations-and-sqlc.md) that migrations stay compatible with the previous version.

## Alternatives

- **Keep the copies and add an origin column:** older versions keep working, but copies and column both have to be carried. It is the close second.

## Consequences

- A loaded seed changes the default pins of all users at once.
- A briefing made before the migration with an outdated copy, but citing the current version, is not marked as changed.
- Older instances are stopped before `migrate` ([`operations.md`](../operations.md#deployment-order)).
