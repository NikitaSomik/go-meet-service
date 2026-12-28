# 0002. A meeting is open, then ended, and its end is learnt from LiveKit's signed webhook

- Status: accepted
- Date: 2026-11-15
- Implemented in: #6

## Context

A meeting begins when a member starts it and stops in one of three ways: its creator ends
it, the plan's time runs out (the monolith's
[0036](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0036-meet-asks-the-monolith-for-permissions-and-limits.md)),
or everyone leaves. Meet sees the first two itself. The third happens inside LiveKit: Meet
is not on the path of the media and does not know who is in the room.

LiveKit sends webhooks, signed with the API secret, among them `room_finished`. Webhooks
arrive at least once: the same one may come twice, and one may come after Meet has already
ended the meeting itself.

*Corrected on 2026-12-23, in #38: per LiveKit's documentation webhooks are best-effort, not
at least once: each is tried several times and then abandoned
([0005](0005-the-creator-may-record-a-meeting-and-meet-hands-the-recording-to-transcript.md)).
The decision stands: a lost `room_finished` is among the consequences below.*

## Decision

- **A meeting has two statuses: `open` and `ended`.** It is `open` from the moment it is
  started, whether or not anyone has joined, and `ended` is final: an ended meeting is not
  joined, ended again or reopened.
- **There is one transition, `open` → `ended`, in the meeting itself**, whatever the
  source: the creator, the time limit or the webhook. Ending an ended meeting changes nothing;
  what the caller is answered is the caller's matter (`409` for the creator, `200` for the
  webhook).
- **When the creator ends the meeting or its time is up, Meet closes the room in LiveKit
  and marks the meeting `ended` itself**, without waiting for the webhook. The room is
  closed first: while LiveKit does not close it, the meeting stays `open`, the creator is
  answered `503` and may ask again, and the time limit tries again at its next round. A
  meeting is never `ended` in Meet with its room still running.
- **An end holds the meeting, as a first join does.** Of an end and a first join at once,
  either the join has opened the room, and the end closes it, or the join finds the
  meeting `ended` and opens none. Whoever waits for the other more than three seconds is
  answered `503`.
- **When the last participant leaves, LiveKit closes the room, and Meet learns of it from
  `room_finished`.** The webhook's signature is verified before its body is parsed; one that
  is unsigned or wrongly signed is `401`. A webhook for a room no meeting has is ignored,
  and the same webhook twice changes nothing; both are answered `200`, so that LiveKit
  does not retry.
- **The webhook's endpoint is `/internal/v1/livekit/webhook`**, outside `/api`, which is
  all nginx routes to Meet from outside, as the monolith keeps `/internal` to itself.
  LiveKit reaches Meet inside the network.
- **The time limit is kept by a round every ten seconds**: Meet asks its database for the
  open meetings whose minutes, counted from the start, are up, and ends each. A meeting
  without a limit is never found. The first round runs when Meet starts, which ends the
  meetings whose time ran out while it was down. A meeting ends at most ten seconds late.

  *Extended on 2026-12-29, in #43: the same round ends an open meeting that no one has joined
  15 minutes after its start, so that it does not stay in the list of meetings going on
  ([0007](0007-the-meetings-of-a-workspace-are-listed-for-whoever-may-view-it.md)). It has no
  room, and LiveKit is not asked. Of this end and a first join at once, either the join has
  opened the room, and the meeting goes on, or the join finds the meeting `ended` and is
  answered `409`. A recorded one has nothing to hand over: its recording state is `empty`.*
- **When a meeting ended is kept; who ended it is not.** No rule depends on it, and the
  logs tell a time limit from the rest.
- **The limits are fixed at the start** and stored with the meeting; a change of plan
  applies from the next meeting (0036).

## Alternatives considered

- **More statuses: `scheduled`, `live`, `empty`.** They would say whether anyone is in the
  room. Lost because no rule depends on it yet: there is no schedule, and who is in the
  room is LiveKit's knowledge, which Meet would only mirror with a delay.
- **Asking LiveKit for the room's state** instead of a webhook, on a timer or when a
  meeting is read. No endpoint open to LiveKit, but an ended meeting would stay `open`
  until someone asks, and every read would wait on LiveKit.
- **Tracking participants from `participant_joined` and `participant_left`** and ending
  the meeting at zero. Meet would repeat what LiveKit already decides, and an event lost or
  out of order would end a meeting with people in it.
- **Waiting for `room_finished` in every case**, also after the creator's end. One path to
  `ended`, but the creator's request would answer before the meeting is ended, and a lost
  webhook would leave it `open` for ever.
- **A timer in memory for each meeting**, set when it starts and again for every open
  meeting when Meet starts. It ends a meeting at its second, not up to ten later. Lost
  because it is three mechanisms where the round is one: the timers, a sweep at start for
  what ran out while Meet was down, and a retry for a room LiveKit did not close. It also
  holds state that a second instance of Meet would not see. This record proposed it; the
  round replaced it when the end was built.
- **Marking the meeting `ended` first and closing the room after.** The creator would
  always get `204`. Lost because a room LiveKit did not close would go on with nobody
  left to end it: the meeting is `ended`, so neither the creator nor the time limit tries
  again.
- **The time limit as LiveKit's own room timeout.** LiveKit bounds how long an empty room
  lives and how long it waits after the last departure, not how long a meeting may last.

## Consequences

- Meet has an endpoint LiveKit calls, outside the cookie check, protected only by the
  signature.
- A meeting whose `room_finished` never arrives and which has no time limit stays `open`.
  Accepted for now: with `BILLING_LIMITS` on, every meeting has a limit.
- A meeting that is started and never joined has no room and gets no webhook; it ends by
  its time limit or its creator. *Since #43 also 15 minutes after its start: whoever comes
  later starts another. That includes a meeting whose joins were all answered `503` because
  LiveKit was down for those 15 minutes.*
- A join opens the room before anyone is in it. When nobody connects within LiveKit's
  timeout for an empty room, five minutes by default, the room finishes and the meeting is
  `ended` with nobody having been in it. Accepted: a meeting nobody came to in five
  minutes is started again; the timeout is LiveKit's `room.empty_timeout`.
- A webhook that LiveKit signed and Meet cannot read is answered `400` and logged as an
  error: it means LiveKit writes its webhooks in a way this Meet does not know.
- The round reads the database every ten seconds, through a partial index on the open
  meetings that have a limit. Two instances of Meet would both run it; the hold on the
  meeting makes the second one find it `ended`. *Since #43 it also reads the open meetings
  nobody has joined, through a partial index of their own.*
- With LiveKit not creating rooms by itself, a meeting whose room LiveKit has closed and
  whose `room_finished` was lost stays `open` with no room behind it: a join is answered a
  token that does not connect, until the creator or the time limit ends the meeting.
- A Meet that runs on the database of the tests ends their meetings by its own clock. The
  tests start their meetings a century from now for that reason.
- A meeting is looked up before the monolith is asked about its reader. So while the
  monolith does not answer, a meeting that exists answers `503` and an id no meeting has
  answers `404`: for that time an answer tells whether an id exists. Accepted, because an
  id is a UUIDv7 that cannot be guessed, and the other way round every mistyped id would
  cost a call to the monolith.
- Revisit when meetings are scheduled, when a rule needs to know who is in the room, when
  Meet runs as more than one instance, or when meeting ids are listed anywhere a
  non-member can see them.
