# 0002. A meeting is open, then ended, and its end is learnt from LiveKit's signed webhook

- Status: proposed
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #PR

## Context

A meeting begins when a member starts it and stops in one of three ways: its creator ends
it, the plan's time runs out (the monolith's
[0036](https://github.com/NikitaSomik/symfony-todo-app/blob/main/docs/adr/0036-meet-asks-the-monolith-for-permissions-and-limits.md)),
or everyone leaves. Meet sees the first two itself. The third happens inside LiveKit: Meet
is not on the path of the media and does not know who is in the room.

LiveKit sends webhooks, signed with the API secret, among them `room_finished`. Webhooks
arrive at least once: the same one may come twice, and one may come after Meet has already
ended the meeting itself.

## Decision

- **A meeting has two statuses: `open` and `ended`.** It is `open` from the moment it is
  started, whether or not anyone has joined, and `ended` is final: an ended meeting is not
  joined, ended again or reopened.
- **There is one transition, `open` → `ended`, in the meeting itself**, whatever the
  source: the creator, the timer or the webhook. Ending an ended meeting changes nothing;
  what the caller is answered is the caller's matter (`409` for the creator, `200` for the
  webhook).
- **When the creator ends the meeting or its time is up, Meet closes the room in LiveKit
  and marks the meeting `ended` itself**, without waiting for the webhook.
- **When the last participant leaves, LiveKit closes the room, and Meet learns of it from
  `room_finished`.** The webhook's signature is verified before its body is read; one that
  is unsigned or wrongly signed is `401`. A webhook for a room no meeting has is ignored,
  and the same webhook twice changes nothing; both are answered `200`, so that LiveKit
  does not retry.
- **The time limit is kept by a timer in Meet**, set from the limit fixed when the meeting
  started. A meeting without a limit has no timer. When Meet starts, it ends the meetings
  whose time ran out while it was down.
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
- **The time limit as LiveKit's own room timeout.** LiveKit bounds how long an empty room
  lives and how long it waits after the last departure, not how long a meeting may last.

## Consequences

- Meet has an endpoint LiveKit calls, outside the cookie check, protected only by the
  signature.
- A meeting whose `room_finished` never arrives and which has no time limit stays `open`.
  Accepted for now: with `BILLING_LIMITS` on, every meeting has a limit.
- A meeting that is started and never joined has no room and gets no webhook; it ends by
  its timer or its creator.
- The timer lives in Meet's memory: one instance. A second instance would need the sweep
  to run on a schedule or a lock on the meeting.
- A meeting is looked up before the monolith is asked about its reader. So while the
  monolith does not answer, a meeting that exists answers `503` and an id no meeting has
  answers `404`: for that time an answer tells whether an id exists. Accepted, because an
  id is a UUIDv7 that cannot be guessed, and the other way round every mistyped id would
  cost a call to the monolith.
- Revisit when meetings are scheduled, when a rule needs to know who is in the room, when
  Meet runs as more than one instance, or when meeting ids are listed anywhere a
  non-member can see them.
