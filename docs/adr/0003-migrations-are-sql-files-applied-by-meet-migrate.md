# 0003. Migrations are SQL files in the binary, applied by `meet migrate`, not when Meet starts

- Status: accepted
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #PR

## Context

Meet gets its first table, `meetings`, and with it the question of how its database
changes from one release to the next. Two things were already true. Meet starts while its
database is still down and reports it through `/health`, so that whatever runs it sees a
service that is up and not ready rather than one that keeps crashing. And `bin/verify-fast`
refuses a change to a migration that is already on `main`, in a directory named
`migrations/`.

## Decision

- **A migration is a plain SQL file in `migrations/`**, numbered, with its `Up` and its
  `Down`. Once on `main` it is never edited; a correction is a new file.
- **The files are built into the binary** (`embed`), so the image carries the migrations of
  its own version and nothing else has to be shipped beside it.
- **They are applied by a command of the same binary, `meet migrate`**, a step of the
  deploy before the new version serves. Locally compose runs it as a one-off service that
  `meet` waits for. It needs only `DATABASE_URL`.
- **Meet does not migrate when it starts**, and does not check the schema's version either.
- **[goose](https://github.com/pressly/goose) runs them**, as a library, through
  `database/sql` on the pgx driver Meet already has. Two runs at once wait for each other
  on a PostgreSQL advisory lock, which is also what lets the tests of several packages
  migrate one database side by side.
- **The tests migrate the database themselves** before they use it, so `make test` needs a
  running PostgreSQL and no step before it.

## Alternatives considered

- **Migrating when Meet starts.** One step fewer in a deploy. Lost because Meet would no
  longer start without its database, every instance would race to migrate on a rollout,
  and the service's database user would need the right to change the schema for its whole
  life rather than for one command.
- **golang-migrate.** As widely used, with separate `up` and `down` files. Its "dirty"
  state after a failed migration has to be cleared by hand, where goose runs each file in
  a transaction and leaves nothing half applied.
- **A runner of our own**: a table of applied versions and a loop over the files, some
  forty lines on the standard library. No dependency, but the lock, the transaction per
  file and the ordering rules would be ours to get right and to test.
- **Atlas or another declarative tool**, which derives the change from the wanted schema.
  More than one table needs, and a second language to describe the schema in.
- **goose's own CLI in the image or on the developer's machine.** The migrations would run
  with a version of the tool that the code was not built with.

## Consequences

- A deploy has an order: `meet migrate`, then the new version. A migration must therefore
  leave the previous version of the code working, since that version still serves while it
  runs.
- A Meet started against a database that was not migrated starts, answers `/health` with
  `200` and fails on the first query with an error in its log. Accepted while one compose
  file and one deploy step guarantee the order.
- goose brings three small modules with it (`go-retry`, `interpolate`, `multierr`).
- `Down` is written and kept honest by review, but nothing runs it: `meet migrate` only
  goes up. Going back is a new migration.
- Revisit when Meet runs where the order of a deploy cannot be guaranteed (then `/health`
  should also compare the schema's version), or when a migration needs code rather than
  SQL.
