# 0006. A meeting may have a name, given by its creator at its start

- Status: accepted
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #PR

## Context

A meeting was known by its id, its creator and when it started. The web client is to list the
meetings of a workspace, and there a list of dates does not say which one is looked for. A call
is often started in a hurry, and the meetings started so far have no name.

## Decision

- **The creator may name a meeting when starting it.** Without a name it starts all the same:
  the answer says `"name": null`, and what to show instead is the page's matter.
- **The name is fixed for the meeting's life**, as its limits and its recording choice are.
- **It is one line of 1 to 200 characters**, counted without the spaces around it, which are
  dropped. One that shows nothing (empty, only spaces, only invisible characters) is refused,
  not read as absent, as an empty parameter is
  ([monolith 0029](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0029-an-empty-query-parameter-is-refused.md)).
  Line breaks, control characters and changes of text direction are refused, as in a user's
  name in the monolith; unlike there, no letter or digit is asked for, so a name may be an
  emoji.

## Alternatives considered

- **A name every meeting must have.** The list would always be readable, but a quick call would
  begin with thinking of a name, and the meetings already started would have none anyway.
- **A default name made by Meet**, such as "Meeting, 14 November". Nothing for the page to do,
  but Meet knows neither the reader's language nor their time zone, and a made-up name could not
  be told from a given one.
- **A name that can be changed.** A slip could be corrected, at the price of an endpoint and a
  rule of who may use it.

## Consequences

- A misspelt name stays. Revisit when someone asks to rename a meeting.
- Every reader of a meeting has to handle one without a name.
- Two meetings may have the same name; the id tells them apart.
