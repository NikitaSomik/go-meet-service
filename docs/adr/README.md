# Architecture Decision Records

Each record captures one decision: the context that forced it, what was chosen, the
alternatives that lost and why, and what the choice costs.

The format is Michael Nygard's original ADR, extended with the "considered options" section
from [MADR](https://adr.github.io/madr/).

These are the decisions inside Meet. A decision that changes the monolith, or the contract
between the two services, is recorded in the monolith's repository:
[0034](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0034-meetings-run-in-a-separate-go-service.md)
(Meet is a separate Go service behind the same origin),
[0035](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0035-access-tokens-signed-with-rs256.md)
(access tokens signed with RS256) and
[0036](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0036-meet-asks-the-monolith-for-permissions-and-limits.md)
(Meet asks the monolith for permissions and limits).

A decision that was later revised is not deleted. It is marked as superseded and links to
the record that replaced it, so the history of how the design got here stays readable. A
decision withdrawn without a replacement is marked as deprecated.

Dates come from git history, and every record links the pull request that implemented it.
New records follow [the template](template.md), one decision each, and are written or
updated in the same pull request as the code. "Alternatives considered" lists only the
options that were really weighed. A new record gets a row in the table below.

A later change to a fact of an accepted record, which leaves its decision standing, is a
dated note in place: *Extended on 2026-11-20, in #12: …*. A changed decision is a new record
that supersedes the old one.

Statuses:

- **proposed** — written down, not implemented yet
- **accepted** — in force, matches the code
- **deprecated** — withdrawn, nothing replaced it
- **superseded** — replaced by the linked record

| # | Decision | Status | Date |
|---|---|---|---|
| [0001](0001-livekit-carries-the-media-behind-a-port.md) | LiveKit carries the media, behind a port that speaks of meetings | accepted | 2026-11-15 |
| [0002](0002-a-meeting-is-open-then-ended.md) | A meeting is open, then ended, and its end is learnt from LiveKit's signed webhook | accepted | 2026-11-15 |
| [0003](0003-migrations-are-sql-files-applied-by-meet-migrate.md) | Migrations are SQL files in the binary, applied by `meet migrate`, not when Meet starts | accepted | 2026-11-14 |
| [0004](0004-meet-keeps-a-members-access-in-memory-and-forgets-it-on-a-signal.md) | Meet keeps a member's access in memory for minutes, and forgets it on the monolith's signal | accepted | YYYY-MM-DD |
| [0005](0005-the-creator-may-record-a-meeting-and-meet-hands-the-recording-to-transcript.md) | The creator may record a meeting: LiveKit records each participant's audio into the S3 storage, and Meet hands the recording to Transcript | accepted | YYYY-MM-DD |
| [0006](0006-a-meeting-may-have-a-name-given-at-its-start.md) | A meeting may have a name, given by its creator at its start | accepted | 2026-12-28 |
| [0007](0007-the-meetings-of-a-workspace-are-listed-for-whoever-may-view-it.md) | The meetings of a workspace are listed for whoever may view it, in the monolith's pages | accepted | YYYY-MM-DD |
