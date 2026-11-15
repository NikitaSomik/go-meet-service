# 0001. LiveKit carries the media, behind a port that speaks of meetings

- Status: accepted
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #PR

## Context

The monolith's record
[0034](https://github.com/NikitaSomik/symfony-todo-app/blob/main/docs/adr/0034-meetings-run-in-a-separate-go-service.md)
chose LiveKit as the selective forwarding unit and left to Meet how it is used. Meet needs
four things from it: a room for a meeting, bounded by the plan's number of participants; a
token that lets one user into that room; the room closed when the meeting ends; and the
news that a room has finished.

LiveKit's server SDK for Go gives all four, with its own types (`livekit.Room`,
`auth.AccessToken`, `livekit.WebhookEvent`) and its own words: room, participant identity,
grant. Meet's words are the meeting, its member and its limits. The handlers are tested
through HTTP with a real PostgreSQL; a LiveKit server in every test run would test LiveKit,
not Meet.

## Decision

- **Meet reaches LiveKit only through a port declared by the meeting code**, in Meet's
  words: open the room of a meeting with its limit of participants, issue a token for a
  user to join it, close it, and read a webhook into "the room of this meeting has
  finished".
- **One adapter implements the port with LiveKit's server SDK.** No LiveKit type, error or
  import leaves the adapter's package; the rest of Meet would compile without the SDK.
- **A meeting has one room, named by the meeting's id.** Nothing else maps one to the
  other, so a webhook finds its meeting by the room's name.
- **The room is created on the first join**, not when the meeting starts: a meeting nobody
  joins costs nothing in LiveKit. Two first joins at once create one room.
- **A participant is a user, by id** (the monolith's 0036): the token's identity is the
  user's id, so a second device takes the place of the first.
- **The browser connects to LiveKit directly** with the address and the token Meet answers;
  media never passes through Meet.
- **A LiveKit token is good for ten minutes and lets its user into one room, nothing
  more.** It is used once, to connect; LiveKit renews it for whoever is in the room. A
  member who has lost the workspace cannot connect with a token issued long before.
- **Meet knows LiveKit by two addresses**: the one it calls itself and the one a browser is
  told. Inside Docker they differ.
- **That a meeting has a room is kept with the meeting**, set under a lock on its row once
  LiveKit has opened the room. A room LiveKit did not open is not remembered, so the next
  join tries again; opening a room that exists changes nothing in LiveKit. A join that
  finds another one opening the room waits for it three seconds, then is refused with
  `503`: while LiveKit is slow, waiting joins do not pile up on the database.
- **Closing a room that is not there is closing it.** LiveKit closes an empty room by
  itself; when Meet then asks to delete it, LiveKit's "no such room" is taken for done.
  Any other failure, a timeout of two seconds included, leaves the meeting open.
- **A webhook is read behind a port of its own**, apart from the rooms': the adapter
  verifies LiveKit's signature and answers in Meet's words, "the room of this meeting has
  finished" or "nothing about a meeting". A room whose name is not a meeting's id, as Meet
  writes one, is nobody's.
- **LiveKit is configured not to create rooms by itself** (`room.auto_create: false`) and
  to send its webhooks to Meet, signed with the key Meet holds. By default LiveKit creates
  the room a token names when its user connects, so a LiveKit token still good would
  bring back the room of an ended meeting, without the limit of participants. With the
  setting, only Meet's first join creates a room. Both settings are in `compose.yaml` and
  have to be made wherever LiveKit runs.
- **Tests replace LiveKit's rooms with a fake behind the port.** The adapter is tested on
  what it produces — the token's identity, room and grants, decoded — and on what it reads:
  webhooks signed by hand, not by the SDK that verifies them. Not against a running server.
- **In development LiveKit runs in docker compose in dev mode**, with its built-in key.
  Where it runs beyond that is open.

## Alternatives considered

- **LiveKit's SDK called from the handlers.** Less code: no port, no adapter. Lost because
  every handler test would need a LiveKit server or a mock of the SDK's clients, and
  LiveKit's types would spread through the code that decides who may join.
- **A port in LiveKit's words** (`CreateRoom`, `DeleteRoom`, `Token`). It would follow the
  SDK one to one and be an interface in name only: replacing LiveKit would change every
  caller anyway. The port names what Meet needs instead.
- **A room created when the meeting starts.** Join would be simpler, with no race for the
  first room. Lost because LiveKit closes an empty room after its timeout and sends
  `room_finished`, which would end a meeting before anyone arrived.
- **A LiveKit server in the tests.** It would catch a change in LiveKit's behaviour, at the
  price of a container and seconds in every run. What LiveKit itself refuses (a participant
  over the limit, a second device) is checked by hand, end to end.

## Consequences

- One more layer to write and keep: the port, the adapter and the fake, which must behave
  like LiveKit where Meet relies on it.
- What LiveKit does by itself — the limit of participants, replacing a second device,
  closing an empty room — has no automated test in Meet.
- The room's name is the meeting's id: an id, not a secret, and it is all a webhook needs.
- A LiveKit that is set up without `auto_create: false` lets the room of an ended meeting
  come back for up to ten minutes, and one set up without the webhook never tells Meet
  that a room has finished. Neither shows in Meet's tests; both are checked by hand
  against the LiveKit of `compose.yaml`.
- Meet's adapter names one more of LiveKit's dependencies directly, Twirp, to tell "no
  such room" from a failure.
- Revisit when a second media server is considered, when the fake and LiveKit are found to
  disagree, or when there is a deploy target and LiveKit and TURN have to run somewhere.
