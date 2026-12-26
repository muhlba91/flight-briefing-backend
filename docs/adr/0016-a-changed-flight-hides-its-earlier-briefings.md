# 16. A Changed Flight Hides Its Earlier Briefings

Accepted, 2026-12-26

## Context

The departure time, the aircraft and the alternate of a flight can change. [ADR 10](0010-briefing-job-lifecycle-extensions-and-route-contracts.md) decides that such a change cancels the active run and queues a new one, but not what becomes of the earlier briefing, which was rated for other values.

## Decision

From the change on, flight list, detail and briefing status return no briefing until a run succeeds. `app.flight.version_floor` takes the highest `version_no` of the flight at the time of the change, and every snapshot up to it is ignored, also as a mark target. The snapshots stay stored and their version numbers continue. Every answer about a flight carries the floor, so that a client which holds an earlier answer drops its briefing. The refresh cooldown does not apply to the change.

This changes earlier records:

- **[ADR 9](0009-asynchronous-briefing-execution.md):** after a change, a failed run no longer leaves the prior snapshot as the latest one.
- **ADR 10:** departure window and route cannot be edited, and another alternate rewrites its name in `app.route.plan_meta`. Points and files of a route stay immutable.
- **[ADR 11](0011-refresh-only-deduplication-and-server-side-refresh-failure.md):** a change ends `refresh_failed` too, as no briefing is left which the failure could concern.

## Alternatives

- **Show the old briefing marked as stale (close second):** its `amber` or `red` is as wrong for the new values as its `green`, and `purple` with a stale mark would still list findings for another time, aircraft or aerodrome.
- **Ignore snapshots created before the change, by time:** a run which ends during the change and clocks of different precision decide wrongly; a version number names exactly the snapshots which exist under the flight lock.
- **Let clients infer a change from the runs:** misses a change which was followed by another run or whose run was cleaned up.
- **Delete the earlier snapshots:** they are immutable ([ADR 5](0005-immutable-briefing-snapshots-and-cited-seeds.md)) and record what the pilot was told.
- **Apply the refresh cooldown:** the flight would be without a briefing until it ends. The queue limits and the station cache already bound the weather traffic.

## Consequences

- A failed or canceled run leaves the flight without a briefing until a refresh succeeds.
- Setting the old values again does not bring the old briefing back.
- The first briefing after a change supersedes none, and no changes since a mark are computed across it.
