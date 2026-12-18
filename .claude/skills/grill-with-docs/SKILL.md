---
name: grill-with-docs
description: Settle a design for go-meet-service with Nikita before any code - interview him in rounds until no decision is open, then write each decision worth keeping as an ADR in the project's template. Use when Nikita wants to discuss a design, an architecture, a new endpoint or a rule before it is built, or says "grill me". When the work is in another of the platform's repositories, it hands over to that repository's copy.
argument-hint: "[the plan, design or question to discuss]"
---

# Grill with docs

**Which repository.** A cloud session may hold several repositories (the monolith, Meet,
Transcript), each with a skill of this name, and only one of them loads. So first find the
repository the work is in: the one the arguments, the ticket or Nikita's request names;
otherwise the repository of the working directory (`git rev-parse --show-toplevel`);
otherwise the one directly under the working directory whose branch has changes against
`origin/main`. When none fits, or more than one, ask Nikita which. When that repository's
`.claude/skills/grill-with-docs/SKILL.md` is not this file (`${CLAUDE_SKILL_DIR}/SKILL.md`), this is
another project's copy: read that file and follow it instead, with the same arguments,
skipping its own "Which repository" paragraph; its `${CLAUDE_SKILL_DIR}` and relative links
mean that file's folder. Otherwise go on, with every command run in that repository (`cd`
there first) and every path under it.

Topic: $ARGUMENTS

Settle the design with Nikita, then keep what was decided in `docs/adr/`. This skill writes
no code and no tickets: `to-spec` and `to-tickets` take the settled design from here, and
`implement` builds it one ticket at a time.

## 1. Learn what is already decided

Before the first question, read `docs/adr/README.md`, the ADRs the topic touches here and in
the monolith (`php-workspace-service`, 0034–0036 and the ones they link), the README's rules
and the code of the packages involved.

Facts come from the code and the docs, never from Nikita: what Meet owns and what the
monolith does, how the neighbouring feature does it, what the tables hold, what LiveKit or
the standard library do. For a sweep across both repositories, send an Explore subagent.
Nikita is asked only for decisions.

While a subagent is still finding facts, no decision is put to Nikita: a question waits
for the facts it rests on. The question of why, in section 2, rests on none and may go
first.

## 2. Interview in rounds

The decisions form a tree: some can be made only once others are settled. A round asks
every decision whose prerequisites are settled, as one numbered list, then waits for
Nikita's answers.

When Nikita has not said why he wants the change, the first round is that question alone,
asked openly, with no options. Then each decision is one of three:

- settled by an accepted ADR or the code: it follows them, and the summary names which;
  when Nikita's request contradicts an accepted ADR, it is a question instead: does the
  request change or is the ADR superseded;
- one whose answer changes what gets built: a question, as below;
- any other: Claude's call, stated in the summary with the choice and a one-line reason,
  so that Nikita can correct it without asking.

Each question of a decision gives:

- the decision, in one line;
- the options, each with its cost: what it takes to build, migrations, load, what it
  closes off later;
- the recommended option and why, worded so that "yes" accepts it.

"Not needed now" is an option when the signal that would make it needed can be named.

```
**Q1. Who may change the workspace's plan?**
- A. The owner only. Cost: nothing new.
- B. The owner and members. Cost: a new permission in the role table, its tests.
➡ A: money stays with one person until a team asks for more. Yes?
```

While answers come in:

- Check each answer against the accepted ADRs. When it contradicts one, say which, and ask
  Nikita whether the answer changes or the old ADR is superseded.
- When Nikita says how something works now, check it in the code. When the code says
  otherwise, show where: the code is how it works now, and the question is whether the code
  changes or the design follows it.
- Stress-test with concrete cases: two requests at once, a webhook twice, late or out of
  order, a user from another workspace, a viewer, an empty parameter, the monolith or
  LiveKit not answering, Meet restarted in the middle of a meeting, a deploy halfway
  through a migration.
- A decision that changes the monolith (its API, its token, a permission, a limit) is
  recorded in the monolith's `docs/adr/`, not here; say so, and which record.
- Use the words of [GLOSSARY.md](../../../GLOSSARY.md). When Nikita and the code name the
  same thing differently, or a new term comes up, ask which name wins, and write it into
  the glossary right then: the term, one or two sentences on what it is, the words to
  avoid.

Rounds go on until nothing is open: every decision taken and every fact it rests on looked
up, none left in a list to check later. Then sum up the design in a few lines and ask
Nikita to confirm it. Nothing is written before he does.

## 3. Write the ADRs

Propose which decisions get an ADR. One does when it is hard to reverse, would surprise a
reader without its context, or came out of a real trade-off. A smaller decision goes into
an existing ADR or nowhere. One ADR holds one decision, so that a later change supersedes
only what it changes.

Each ADR follows `docs/adr/template.md` and the rules in `docs/adr/README.md`, like the
records around it:

- File `docs/adr/NNNN-the-decision-as-a-phrase.md`, numbered after the highest one; the
  title is the decision as a sentence.
- `Status: proposed`. `Date` and `Implemented in` stay as placeholders until it reaches
  `main`: the date comes from git history, the PR number from the PR.
- Context: what forced the decision. Decision: stated as rules. Alternatives considered:
  only the options weighed in this discussion, each with why it lost. Consequences: what it
  costs, what it makes harder, and the signal that would make us revisit it.
- An ADR it replaces gets `Status: superseded by [NNNN](NNNN-....md)` and is otherwise left
  as it is.
- The record gets a row in the table of `docs/adr/README.md`.
- A new rule is linked from the README's rules and, if the code does not show it at a
  glance, from the rules in `CLAUDE.md`.

Show the ADRs as a diff. They are drafts until Nikita says they are right. Commits, push and
the pull request follow `CLAUDE.md`.

## 4. Hand over

End with the ADRs written, the decisions that stayed out of them in a few lines, and the
next step:

- `/to-spec` when the work shows one of the signs in [to-spec](../to-spec/SKILL.md), and
  which;
- `/to-tickets` otherwise, straight from this discussion.

Either one reads this conversation, so it runs in this session, before it is cleared.
