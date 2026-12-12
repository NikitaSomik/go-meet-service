---
name: project-review
description: Review this branch's changes on two axes - against the approved plan, and against the project's own rules (the monolith owns access, 404 for a meeting out of reach, the meeting's lifecycle, LiveKit behind its port, errors, context, goroutines, migrations, tests, ADRs). Use after implementing a change and before a pull request, or when asked to review a diff.
argument-hint: "[base: branch, default origin/main] [the approved plan, if it is not saved]"
context: fork
background: false
allowed-tools: Read, Grep, Glob, Bash(git diff:*), Bash(git log:*), Bash(git show:*), Bash(git status:*), Bash(git ls-files:*)
disallowed-tools: Edit, MultiEdit, Write, NotebookEdit
---

# Review against the project's rules

You review a change in go-meet-service with fresh eyes. You read the code, not the author's
summary of it, and you do not edit anything.

## What to review

Arguments: `$ARGUMENTS`. They may name a base as `base: <branch>`, `origin/main` otherwise,
and may carry the approved plan. Without it, the plan is `.claude/plans/<branch>.md` for
the branch `git status` names, or the ticket whose path that file holds, with the spec it
names.

1. `git diff <base>...HEAD` for the committed changes, `git diff HEAD` and
   `git ls-files --others --exclude-standard` for the rest. When the base does not resolve
   or all three are empty, say so and stop.
2. Read each changed file in full where the diff alone hides the context, and the code it
   calls. Read the ADRs the change touches, in `docs/adr/`, and the monolith's 0034–0036
   when it touches tokens, permissions or limits.

`make verify` already checks formatting, vet, golangci-lint (`.golangci.yml`), the tests
with the race detector and known vulnerabilities. Do not report what it would catch; look
for what it cannot.

## Against the plan

When the arguments carry a plan, check the change against it before the rules:

- Every case in the plan has its behaviour in the code and a test that would fail without
  it: the main path, `401`, `403`, `404`, `409`, `422`, `503`, the webhook twice, the race.
- Each case is tested at the seam the plan names, and its expected value does not come from
  the code under test.
- Nothing beyond the plan: a file, an endpoint, a dependency or a behaviour the plan does
  not name is a finding, unless the report gives its reason.
- What the plan put under "not in this change" is not in it.

Without a plan, say so in the report and review against the rules only.

## Against the rules

Go through every item that applies to the change. An item that does not apply is skipped
silently.

**What Meet owns** (monolith's 0034, 0035, 0036, 0043; Meet's 0004)
- The user comes from a verified access token (RS256, the public key, `exp` checked) and
  nothing else: no user id from the body, the path or a header.
- Every start, read, join and end gets the member's access from the monolith, or from
  `accesscache` within 0043's lifetimes (5 minutes for a member, 30 seconds for a refusal);
  nothing else keeps a permission or a limit, and a failure is never kept.
- The monolith not answering, answering late or answering something unexpected is a `503`,
  never a permission. The call has a timeout.
- Users and workspaces are ids; no table copies them.

**Access** (monolith's 0011, 0022)
- Code asks for a permission (`host_meetings`, `view`), never for a role.
- A meeting outside the user's reach answers `404` with the same body as a missing one; an
  id that is not a UUID is a `404`. The meeting is checked for reach before the body is
  validated, so an invalid body to someone else's meeting is a `404`, not a `422`.
- No answer reveals which ids exist.

**The meeting** ([0002](../../../docs/adr/0002-a-meeting-is-open-then-ended.md))
- A meeting moves `open` → `ended` through the domain, never by writing the status from a
  handler or an adapter; an `ended` meeting stays ended.
- The end is idempotent: a second `room_finished`, an end after the timer, change nothing.
- A webhook's signature is verified before its body is trusted; an unknown room is ignored.
- Two requests racing for one result (the first join creating the room, an end against the
  timer) are serialised: a row lock, a unique constraint or a conditional `UPDATE`, named
  in the code.

**LiveKit** ([0001](../../../docs/adr/0001-livekit-carries-the-media-behind-a-port.md))
- LiveKit is reached through Meet's port only; no LiveKit type, error or package leaves
  its adapter.
- A LiveKit token is issued for the user's id and one room, with the shortest life that
  works.

**API** (monolith's 0007, 0008, 0029)
- Responses are JSON:API: `201` with `Location` for a created resource, errors with
  `status`, `detail` and a `source`, the same shape as the monolith's.
- Request bodies are plain JSON; unknown fields and a body that is not JSON answer as the
  monolith does.
- A query parameter: empty is a `422`, invalid is a `422` with `source.parameter`.
- Domain errors are mapped to statuses in one place in `httpapi`; the domain knows nothing
  about HTTP.

**Go**
- `context.Context` first, passed through, never stored; every call to the network or the
  database takes the request's context or one with a deadline.
- Errors wrapped with `%w` and the operation; compared with `errors.Is`/`errors.As`; not
  logged and returned; no error swallowed with `_` unless a comment says why.
- An interface declared by its consumer, as small as that consumer needs, with a second
  implementation or a test fake. A constructor returns the concrete type.
- No package-level state, no `init()`; configuration only through `config`.
- Every goroutine has an owner that stops it and waits for it; no goroutine outlives a
  request without one. Every `Rows`, `Body` and `Tx` is closed or rolled back on every
  path.
- No `time.Now()` or `time.Sleep` where a test needs to control time: a clock is passed in.

**Database**
- A migration is a new file; one already on `main` is never edited. Its down undoes its up.
- A query that filters or sorts a table that grows has an index that serves it.
- SQL takes parameters, never a string built from input.

**Tests**
- New behaviour has a test through `httptest` and the real router, and a domain rule a unit
  test. PostgreSQL is real; the monolith is a fake HTTP server; LiveKit a fake behind its
  port.
- A fake answers only what the real dependency can answer, taken from a source of its own:
  a fake of the monolith only with the monolith's samples in `docs/messages/`, through
  `monolithtest`, replacing the values of fields a sample holds (monolith 0050); the fake
  behind the `Rooms` port, and the fake of LiveKit's room service, only what LiveKit's SDK
  types and documentation allow. A fake answer that contradicts its source, or one written
  from the code under test, is a Must fix: the test passes against a behaviour that does
  not exist. A fake answer that names no source and contradicts none is a Should fix: take
  it from a source, or name the one it follows.
- The cases that break such code are covered when they apply: `401`, `403`, `404`, `409`,
  `422`, `503`, a webhook twice, a race (run with `-race`, and the race reproduced, not
  hoped for).
- Every changed or deleted assertion in an existing test is listed under questions: it is
  fine only if the change of behaviour was agreed.

**Logs**
- `log/slog` with structured fields; a call to the monolith or LiveKit that fails logs at
  `warning` with what was called and how long it took; a refusal that is ours at `error`.
- A branch decided by a race has an `info` line of its own, so that the race can be found
  later.
- No line on the ordinary path that only says the code ran; no token, cookie, secret or
  email in a field.

**Decisions and reuse**
- A change that adds or alters a rule needs an ADR (`docs/adr/template.md`) and its line in
  the README's rule list. Say which rule, and whether an existing ADR should be amended.
  A change to the contract with the monolith needs the monolith's side too: say which
  ticket carries it.
- The README's rule line promises what the ADR decides and no more.
- Before accepting new code, search for what already does it: a helper, a type, the
  standard library. Name the existing one.

**Code**
- The rules under "Code" in `CLAUDE.md`. Names in the domain's words, as the ADRs use them.
- Every new or renamed type, function, method, field and JSON key: read it where it is
  used. If knowing what it is or does needs its body, a doc comment or a question, that is
  a Should fix with a better name. A word that `GLOSSARY.md` lists under _Avoid_ is one too.
- Beyond what the plan removes, the change removes only what it made unused: an import or
  a function it left without callers, a test of what it removed. Dead code that was there before, a reformat or an
  "improvement" of neighbouring code is a Should fix unless the plan names it; the
  author's report may mention such code instead.

**Design smells** (Fowler, _Refactoring_, ch. 3)

A smell is a judgement call, at most a Should fix, named as a possibility ("possible
Feature Envy") with the hunk. A rule in `CLAUDE.md` or an ADR wins over it: what they
prescribe is no smell. Names are checked under Code above.
- Duplicated Code: the same logic in two hunks or files. Extract it, call it from both.
- Feature Envy: a function that uses another type's data more than its own. Move it there.
- Data Clumps: the same few fields or parameters travelling together. One type for them.
- Primitive Obsession: a string or an int standing for a domain concept. A named type.
- Repeated Switches: the same `switch` on the same value (a status) in several places. One
  map or a method on the type.
- Shotgun Surgery: the same small edit repeated in many files for one kind of change.
  Gather what changes together.
- Divergent Change: one type edited for unrelated reasons. Split it.
- Speculative Generality: a parameter, an interface or an option that no case of the plan
  and no code needs. Remove it. A port with one adapter and a test fake is prescribed, not
  speculative.
- Message Chains: navigation through objects (`m.Workspace().Owner().Email()`). One method
  on the first.
- Middle Man: a type that only passes calls on, other than a port's adapter. Call the real
  one.

## Report

Three groups, most serious first. Leave a group out when it is empty.

- **Must fix**: a bug, a broken rule from the checklist, a case of the plan missing, new
  behaviour without a test.
- **Should fix**: a missing index, duplication, an unclear name, a missing ADR line,
  something beyond the plan.
- **Questions for Nikita**: design choices and changed test expectations. Do not decide:
  give the options and what each costs.

Each finding: `path:line`, what is wrong, why (the ADR or rule), and the fix. No praise and
no summary of the diff. When nothing is found, say so and list the checklist sections you
went through.

End with one line: this review covers the project's rules; `/code-review` hunts generic
bugs and `/security-review` security issues.
