# Flight Briefing Backend (Read Me First)

The backend of a briefing assistant for VFR (visual flight rules) flights. The repository is public. There is no application code yet.

## Layout

- `README.md`: purpose, status and the advisory notice
- `CONTRIBUTING.md`: CLA, checks and commit style
- `llms.txt`: machine-readable index
- `docs/`: documentation, indexed in `docs/README.md`
- `Makefile`, `mise.toml`: check targets and pinned tools
- `.github/workflows/`: checks, security scans and release-please
- `work/`: gitignored temporary working data, never committed, reviewed or linted

## Safety Rules

- Advisory only: never make or suggest a go/no-go decision.
- Official briefing sources remain mandatory, and the output says so.
- Unknown is never green: missing, stale, unparseable or conflicting data can only make a result worse.
- Calculations run in tested code, never in a language model. A model may escalate a rating, never downgrade it.
- Show the source, timestamp and age of the data behind every flag, and the original text next to any summary.
- List everything that could not be checked.

## Boundaries

- Never commit secrets, personal data, real pilot or aircraft data, or copyrighted or access-restricted aeronautical content; use invented test data.

## Working Rules

- Write in the owner's style: use the `style-write` skill, from the style guide, before creating a file or text.
- Work on a branch; `main` takes changes through pull requests, and the owner merges; only automated dependency updates merge by themselves.
- Run `make check` when a change is finished.
- Commit and push only when asked. Commits follow `CONTRIBUTING.md` and carry no attribution.
