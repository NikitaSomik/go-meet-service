# go-meet-service

Meet: the video meetings of the team workspace platform, a Go service beside the Symfony
monolith [php-workspace-service](https://github.com/NikitaSomik/php-workspace-service).
LiveKit carries the media; Meet decides who may start and join a meeting and keeps track of
it. The point of the project is the decisions: each one is an ADR in `docs/adr/` (template
and rules: `docs/adr/README.md`), and the README links every rule to its ADR. Decisions that
change the monolith are recorded there (0034–0036); decisions inside Meet are recorded here.

## How we work

- Nikita sets the direction. System design and architecture are decided together, in
  discussion, before code, with the `grill-with-docs` skill: questions in rounds, then the
  ADRs. Nikita runs `/to-spec` for work that shows one of its signs and `/to-tickets` to cut
  the work into tickets. Claude writes the code.
- Answer the question asked; do not jump to plans, pull requests or side topics.
- Open questions are settled before coding, not guessed. Where there is a choice, Claude
  lays out the options with their cost and recommends one. "Not needed now" is a valid
  answer when it names the signal that would make it needed.
- A change that involves decisions is built with the `implement` skill: an approved ticket
  or one plan with its questions and approaches, tests first, code, verify, reviews,
  report. A typo, a rename or a comment is made directly.
- A decision worth keeping gets an ADR: Context / Decision / Alternatives considered /
  Consequences, updated in the same pull request as the code.
- Everything in the repository is in English: code, comments, ADRs, commits, pull requests.
- One task, one branch from `main`, named `feature|fix|refactor|chore/<area>-<what>`;
  never commit to `main`, never rewrite a pushed branch. A generated name such as
  `claude/project-thread-4f7r99` is never used: a cloud session that starts on one
  switches to a named branch from `main` before its first commit, and never pushes it.
- Commit locally as the work goes; push or open a pull request only when Nikita says so;
  Nikita merges. A commit not yet pushed may be amended.
- Commits follow [Conventional Commits 1.0.0](https://www.conventionalcommits.org/en/v1.0.0/):
  one line, `type(area): lowercase imperative summary`, no period, no body, no trailers.
  The type is one of `feat`, `fix`, `refactor`, `test`, `docs`, `ci`, `chore`; a change
  that breaks a contract (an API, a message, a schema) is marked with `!` before the colon
  (`feat(httpapi)!: …`). A pull request's title is its commit line. Author
  `Mykyta <nikitasomusev@gmail.com>` (Nikita), unsigned
  (`git -c commit.gpgsign=false commit`). The area is a package or `docs`, `ci`, `claude`.
- Pull requests are described with the `pr` skill: no Claude attribution or "Generated
  with" line; do not assign Nikita or request his review.
- After a task that went harder than it should have, Nikita may run `/retro`: it proposes
  changes to the checks, skills and rules, and changes nothing by itself.

## Commands

Go runs on the host, at the version `go.mod` names (`toolchain`; `GOTOOLCHAIN=auto` fetches
it). PostgreSQL and LiveKit run in Docker: `make up` first. `make help` lists the targets.

- `make verify-fast`: what the branch changed: formatting, `go vet`, golangci-lint on the
  new code, the tests with the race detector, no new `//nolint` or `t.Skip`, no edited
  migration from `main`. The Stop hook runs it.
- `make verify`: everything CI runs. Work is done when this is green.
- `make fmt`: format the code.
- One test: `go test -race -run TestHealth ./internal/httpapi/`
- Tests that touch the database read `TEST_DATABASE_URL`; `make test` sets it to the
  database of `make up`. A test never skips because the database is missing: it fails.
- Secrets go to `.env.local`, never to a tracked file.

## Done means

- `make verify` is green, and the report shows the commands and their output, not
  "tests pass".
- Every behaviour has an allowed case and a refused one, each with its test; coverage does
  not mean the cases are covered.
- A failing check is fixed in the code. Checks are never loosened: no edits to their
  configs, no `//nolint`, no `t.Skip`, no test expectation changed to fit the code unless
  the change of behaviour was agreed.
- Before a change is shown for a pull request, the `project-review`, `code-review` and
  `security-review` skills have gone through it, and each finding is fixed or answered.
  They run from this repository's directory (`cd` there first), and `project-review` gets
  `repo: <its path>`: a cloud session may hold several repositories and start above them,
  and each review reads the diff of the working directory.

## Rules the code does not show at a glance

- Meet owns meetings only. Who a user is, what they may do in a workspace and what its plan
  allows belong to the monolith: Meet verifies the access token with the public key
  ([0035](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0035-access-tokens-signed-with-rs256.md))
  and asks the monolith's internal endpoint
  ([0036](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0036-meet-asks-the-monolith-for-permissions-and-limits.md)).
  When the monolith does not answer, Meet refuses with `503`; it never guesses a permission.
- Meet keeps a member's access in memory for up to 15 minutes and forgets it on the
  monolith's signal; while the signals are lost, for up to 5 minutes. It keeps no table of
  members, roles or plans
  ([0004](docs/adr/0004-meet-keeps-a-members-access-in-memory-and-forgets-it-on-a-signal.md)).
- Users and workspaces are referred to by id; Meet's database has no copy of them.
- The API is the monolith's: JSON:API responses, plain JSON request bodies, a meeting
  outside the user's reach answers `404`, not `403`; an empty parameter is a `422`
  ([0034](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0034-meetings-run-in-a-separate-go-service.md)).
- LiveKit is reached only through Meet's port for it; no LiveKit type leaves its adapter
  ([0001](docs/adr/0001-livekit-carries-the-media-behind-a-port.md)).
- A meeting is `open`, then `ended`, and never opens again; its end is learnt from LiveKit's
  signed `room_finished` webhook ([0002](docs/adr/0002-a-meeting-is-open-then-ended.md)).
- A meeting is recorded only when its creator chose so at its start: only audio, one
  recording per participant's track, handed to Transcript until it answers `202`
  ([0005](docs/adr/0005-the-creator-may-record-a-meeting-and-meet-hands-the-recording-to-transcript.md)).

## Code

- The standard library first (`net/http` routing, `log/slog`, `context`, `errors`), a
  dependency only for what it cannot do well (the PostgreSQL driver, LiveKit's SDK). A new
  dependency is agreed with Nikita before `go get`.
- Layout: `cmd/meet` wires the service; `internal/<package>` holds the rest, one package
  per concern (`httpapi`, `accesstoken`, `accesscache`, `meeting`, `postgres`, `livekit`,
  `monolith`, `transcript`, `config`), and two are imported only by tests: `monolithtest` gives the
  monolith's samples, `postgrestest` empty tables of a test's own;
  `migrations/` holds the SQL files. The domain package imports no adapter; adapters import
  the domain.
- `context.Context` is the first parameter of anything that does I/O or may block, and is
  never stored in a struct.
- Errors are returned, not logged and returned. Wrapped with `%w` and the operation that
  failed (`fmt.Errorf("load meeting %s: %w", id, err)`), compared with `errors.Is` and
  `errors.As`. A refusal the API answers is a sentinel or a type in the domain package
  (`ErrMeetingEnded`), mapped to a status in one place in `httpapi`. `panic` only for a
  programming error at start.
- An interface is declared where it is used, holds the methods that consumer calls and no
  more, and has a real second implementation or a test fake. A constructor returns the
  concrete type.
- No global state: no package-level variables other than sentinel errors, constants and
  the `embed.FS` of the migrations, no `init()`. Configuration comes from the environment
  once, in `config`, and is passed down; nothing else reads `os.Getenv`.
- Time comes from a clock that is passed in where a test needs to control it; nothing
  sleeps in a test.
- A goroutine has an owner who stops it and waits for it; a shared value is guarded or
  owned by one goroutine. `go test -race` is the floor, not the proof.
- Meaning on the surface: a condition that decides behaviour is a plain `if`; no bare
  `nil`, `""` or `0` argument that carries a meaning; a `bool` parameter that changes
  behaviour becomes two functions or a named type.
- A comment only for a reason the code cannot show; none that restate a name or a body,
  and none in Docker or compose files. Exported identifiers get a doc comment only when the
  name does not say it all.
- A name reads at its call site without opening the body, in the domain's words
  ([GLOSSARY.md](GLOSSARY.md)) and in Go's: short, no stutter (`meeting.Meeting`, not
  `meeting.MeetingModel`), no `Get` prefix on getters, initialisms in one case (`userID`,
  `HTTPClient`), no type suffix such as `Impl`, `Service`, `Manager` or `Interface`. A
  function is named for all it does or returns; when no honest name fits, the design is
  wrong, not the name. A port is named after its role (`Rooms`, `Access`), its adapter after
  what it talks to (`livekit.Rooms`). A test is named for the behaviour it pins
  (`TestHealthAnswers503WhenTheDatabaseIsDown`), table cases by what differs.
- Tests: the standard `testing` package, table tests where cases differ by data, `t.Helper`
  in helpers, `t.Context()` for a test's context. HTTP through `httptest` and the real
  router; the monolith replaced by a fake HTTP server, LiveKit by a fake behind its port,
  PostgreSQL real.
- Non-ASCII test data is Latin with diacritics (`MÜLLER@example.com`).

## Dead end

A dead end is a fact, not a mood: the same symptom reported again after its fix, the same
place edited a third time or an own change reverted, three failed attempts at one problem,
replies growing shorter and sharper, or "stop, meta-position" from Nikita. Sharpness means
the approach is wrong and information is being lost, not a reason to apologise. Stop
editing and follow the `dead-end` skill.

## Rails

In `.claude/settings.json`:

- Deny rules keep the check configs (`.golangci.yml`), CI, the Makefile,
  `bin/verify-fast` and `.claude/hooks/` unedited, and refuse commands that throw away
  work or data, such as `docker compose down -v`. `git push`, opening a pull request,
  `go get` and `go mod tidy` ask first.
- After each edit a hook runs `gofmt` on the Go code.
- Before Claude finishes, `.claude/hooks/verify-before-stop` runs `bin/verify-fast`; while
  it fails, Claude keeps working. In a cloud session without the database it asks once for
  `make up`; if the database cannot start, the report says the checks did not run.

The rails are changed by Nikita.
