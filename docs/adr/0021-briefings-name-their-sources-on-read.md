# 21. Briefings Name Their Sources on Read

Accepted, 2026-12-28

## Context

Neither a briefing nor the app says clearly where its data comes from. Reference data is prepared by the operator, so only the operator can name its origin.

## Decision

The sources of a briefing are computed when it is read: the weather source from the reports in its inputs, the reference data from the edition it cites and its optional attribution. Nothing is added to a snapshot. A `NIL` or `CNL` report stores no text, so it is not credited although it can cap a rating.

The operator text is served by the backend from the setting `OPERATOR_TEXT`, so that instance settings stay in one place and in the API contract.

This changes two earlier records:

- [ADR 5](0005-immutable-briefing-snapshots-and-cited-seeds.md): the attribution of a cited edition may change in place, as it stays out of the content hash.
- [ADR 4](0004-generic-oidc-and-sessions.md): `GET /api/about` joins the public routes. It reads no database and answers only the operator text.

## Alternatives

- **Store the sources in each snapshot:** they cannot change afterwards, but earlier briefings would have none. It is the close second.
- **Attribution inside the content hash:** one rule for the whole file, but a corrected credit would need a new edition.
- **A fixed list in the frontend:** no backend change, but it would claim sources a briefing did not use.
- **A file which the web server of the frontend serves as operator text:** readable while the backend is down, but a second place to configure and outside the contract.

## Consequences

- Earlier briefings name their sources too.
- A corrected attribution or a renamed provider also changes what earlier briefings show. A load corrects the attribution of the edition it loads, so correcting an earlier edition needs a rollback with `--allow-older` and a roll forward.
