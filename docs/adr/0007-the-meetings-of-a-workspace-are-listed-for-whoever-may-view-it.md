# 0007. The meetings of a workspace are listed for whoever may view it

- Status: accepted
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #PR

## Context

A meeting could be read only by its id, so a member could join only one whose link they had been
given. The web client is to show a workspace's meetings: those going on now, to join, and those
that have ended.

## Decision

- **`GET /api/v1/meetings` lists the meetings of one workspace**, the last started first, to a
  member who holds `view` there, the permission that reads a single meeting. A workspace that
  does not exist or is not the user's answers `404`, as a meeting outside their reach does.
- **`filter[workspace_id]` is required.** Without it the request is refused with a `422`: Meet
  asks the monolith about a member in one workspace, and does not know which others are theirs.
- **`filter[status]` takes `open` or `ended`**; without it both are listed.
- **The rest is the monolith's**: pages by `page[number]` and `page[size]` with its bounds, 20 to
  a page unless asked otherwise, `links` to the first, last, previous and next page, the totals
  in `meta.page`
  ([monolith 0008](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0008-json-api-responses-plain-json-requests.md)),
  and an empty parameter refused
  ([monolith 0029](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0029-an-empty-query-parameter-is-refused.md)).
- **A listed meeting is the resource a read gives**, with nothing left out.

## Alternatives considered

- **`GET /api/v1/workspaces/{id}/meetings`**, as the monolith nests its tasks. A path that says
  what it needs, but `/api/v1/workspaces` is the monolith's, and nginx would have to send a part
  of it to Meet.
- **Pages by a cursor.** A meeting started while someone turns the pages would not push one onto
  the next page a second time, but the client would handle two kinds of pages, and a workspace
  has few meetings beside its tasks.
- **The meetings of all the user's workspaces at once.** One request for a home page, but the
  monolith would need an endpoint that says which workspaces are the user's.
- **Who is in each meeting now.** Useful for "who is there already", but Meet would ask LiveKit
  about every open meeting on every list.

## Consequences

- Meeting ids are now seen by every member of the workspace, who may join its meetings anyway;
  nobody else sees them.
- A meeting started or ended between two pages moves the others by one: the client may get one
  twice and tells them apart by id.
- The page and the total are read one after the other, so they may differ by a meeting started
  in between.
- Revisit the pages when a workspace has so many meetings that counting them is slow.
