# 0005. The creator may record a meeting: LiveKit records each participant's audio into the S3 storage, and Meet hands the recording to Transcript

- Status: accepted
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #36 (the choice), #37 (the tracks), #38 (the hand-over)

## Context

The first version of meetings had no recording
([monolith 0034](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0034-meetings-run-in-a-separate-go-service.md)).
Transcripts of meetings are next, made by a third service, Transcript, which transcribes
each participant's audio on its own so that every phrase names who said it
([py-transcript-service 0003](https://github.com/NikitaSomik/py-transcript-service/blob/main/docs/adr/0003-a-transcript-belongs-to-its-meeting.md)).

LiveKit records with Egress. Per LiveKit's documentation, a track egress exports one track;
an Opus audio track is re-encoded as stereo Opus in an OGG file, uploaded to the storage
configured, any S3-compatible one included (with path-style addressing). A file does not
begin when its track is published: with LiveKit 1.14.0 and Egress 1.15.0 it began 0.8
seconds after the publishing when the egress was asked for at once, and 9.7 seconds after
when it was asked for 9 seconds later. LiveKit reports when the file began.

Per LiveKit's documentation, webhooks are best-effort: each is tried several times and then
abandoned, duplicates happen, and they are delivered in order, so a webhook that is refused
holds back every later one until LiveKit gives up on it
([0002](0002-a-meeting-is-open-then-ended.md) said "at least once"). LiveKit's API lists a
room's egresses with their status, their files and when each file began, and keeps an ended
one for 24 hours. When the upload to storage fails, the recording is lost, unless Egress is
given a backup storage.

## Decision

- **The creator chooses, when starting a meeting, whether it is recorded**, and may give
  its language (English, German or Ukrainian). Both are stored with the meeting and fixed
  for its life, as its limits are.
- **Participants are told before they enter**: the meeting's answer to a read and to a join
  says that it is recorded, and the page shows it.
- **Only audio is recorded, one track egress per participant's audio track**, into the
  recordings bucket of the S3 storage, which Meet and Transcript reach through the S3 API
  only; development runs RustFS
  ([py-transcript-service 0011](https://github.com/NikitaSomik/py-transcript-service/blob/main/docs/adr/0011-recordings-are-kept-in-s3-storage-run-by-rustfs-in-development.md)). The storage is the platform's shared one
  ([monolith 0054](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0054-one-s3-storage-serves-the-platform-from-the-monoliths-compose.md));
  its key is in Egress's configuration only, and Meet names nothing but the file's path.
- **`track_published` wakes the round.** When LiveKit reports it for an audio track in the
  room of a recorded meeting, Meet stores the track as `waiting`, answers `200` at once and
  wakes the round below, which starts the egress. The next pass, ten seconds later, tries
  again what LiveKit refused. A webhook answers `200` whatever Meet makes of it, so that no
  refusal holds back the webhooks behind it. Only one Meet cannot store, because its
  database does not answer, is refused, so that LiveKit sends it again.
- **A track has at most one recording, by its id.** A webhook that comes twice stores
  nothing more. A request for an egress that timed out may have started one, so before
  asking again the round looks for it in LiveKit's list.
- **A track's recording is `waiting`, `recording`, then `finished` or `failed`**, and the
  round learns the end from LiveKit's list of egresses; Meet does not read `egress_ended`.
  A `finished` one keeps its file's key and **when the file began, which is the track's
  start for Transcript**, never when the track was published. `failed` are: an egress
  LiveKit reports failed or no longer knows, one still running ten minutes after its
  meeting ended, and a track still `waiting` when its meeting has ended and LiveKit has no
  egress of it.
- **Meet's port for LiveKit gains recording a track and listing a room's egresses**, and
  reads `track_published` from the webhook; no LiveKit type leaves its adapter
  ([0001](0001-livekit-carries-the-media-behind-a-port.md)).
- **Egress and the Redis it shares with LiveKit run in Meet's compose, and only beside the
  monolith**, where the shared storage is. Egress keeps no recording on its own disk, and a
  track is given a CPU cost measured for audio, not the default half a CPU.
- **Meet hands the recording to Transcript once the meeting is `ended` and none of its
  tracks is still `waiting` or `recording`**: `POST /internal/v1/recordings` on Transcript,
  with a service token, the meeting's and the workspace's ids, the language, the `finished`
  tracks (user id, key, start) and the users whose track `failed`. A meeting whose tracks
  all failed is handed over all the same, so that its page can say so.
  A recorded meeting that ended with no track at all is not handed over: the meeting's
  answer says its recording is `empty`, and while it is not settled `recording`, then
  `handed_over`, so that the page knows whether to wait for a transcript.
- **The round that keeps the time limit, every ten seconds, also starts the egresses of
  `waiting` tracks and asks LiveKit about the `recording` ones.**
- **Beside the round, every ten seconds too, Meet hands over** the meetings that are ready
  and not handed over yet, and keeps trying until Transcript answers `202`. When it was
  handed over is stored with the meeting. A recording Transcript refuses holds back no other
  one; when Transcript does not answer, or answers `502`, `503` or `504`, the rest waits for
  the next pass, which begins after the recording that was tried.

## Alternatives considered

- **One mixed audio track for the room (an audio-only room composite).** One file and one
  egress per meeting, but Transcript would not know who said what.
- **Participant egress, audio and video of a participant.** It is transcoded and records
  video nobody transcribes.
- **LiveKit's auto egress, which records every published track by itself.** No start to
  store or repeat, but it records video too and has no setting for audio alone.
- **Learning the end from `egress_ended`, with the list for a lost one.** The end is known
  up to ten seconds sooner, but the list has to be asked anyway, so the webhook would be a
  second way to the same state.
- **Recording every meeting.** Nothing to choose, but people would be recorded without
  anyone deciding to, which GDPR does not allow.
- **Uploading the files' bytes to Transcript, or an event on RabbitMQ.** Weighed in
  [py-transcript-service 0002](https://github.com/NikitaSomik/py-transcript-service/blob/main/docs/adr/0002-transcript-transcribes-the-recordings-meet-hands-over.md):
  the files are in the S3 storage already, and neither service runs a consumer.
- **Transcript receiving `egress_ended` itself.** LiveKit would be known in two services.
- **Starting the egress inside the webhook and answering `503` when LiveKit refuses**, so
  that LiveKit sends the webhook again. Nothing to store, but LiveKit gives up after a few
  tries, and until it does, every later webhook of the server waits, `room_finished`
  included.

- **Handing over inside the round.** One loop instead of two, but while Transcript is slow or
  catches up on what it is owed, no egress starts and no meeting ends: the first words of
  whoever joins would be lost.

## Consequences

- The words said before a track's file begins are lost: about a second after each joining
  or publishing again, and more while `track_published` is late or LiveKit refuses: Meet
  asks again every ten seconds. A track refused until its meeting ends is lost whole.
- Egress refuses tracks its CPU has no room for, by the cost it is given: on 4 CPUs the
  default took 9 of 10 tracks published at once, and a cost of 0.15 took all 10. Revisit
  the cost, or run a second Egress, when tracks wait in a real meeting.
- If Meet is down for more than 24 hours after a meeting, LiveKit has forgotten its
  egresses and its tracks count as `failed`, though their files are in the storage.
- A failed upload loses that participant's track: the transcript has the others' phrases
  only. Revisit with the first lost track: Egress's backup storage.
- A recorded meeting costs Meet one more table, one more webhook and a hand-over that it
  owes until Transcript takes it.
- The time limit shares its round with the tracks, so while LiveKit is slow to answer about
  them, or has many of them to start or tell of, a meeting may end later than ten seconds
  after its limit. Revisit when a round takes longer than ten seconds: the time limit gets
  a round of its own.
- Every audio track is recorded, the sound of a shared screen included: Transcript will
  give its words to whoever shares. Revisit when a transcript shows it: LiveKit names a
  track's source.
- The rounds are one at a time in one Meet. Two that run at once, for longer than a deploy,
  could each start an egress of the same track; they need a claim on the track first.
- A `track_published` that LiveKit abandons leaves its track unrecorded, and nothing notices.
  Revisit with the first such track: the round could compare a recorded room's
  participants with its tracks.
- A recording is handed over once, with the tracks Meet knew of when the pass began. One
  whose `track_published` comes later is not in the transcript, nor is its user among the
  lost. The meeting has ended by then, so nothing more of that track can be recorded.
- `empty` is what Meet knows so far: a `track_published` that comes after the end turns it
  into `recording`, and the lost user is handed over. Revisit both when webhooks come late
  in real meetings: a hand-over that waits a minute after the end.
- A recording Transcript keeps refusing is offered every ten seconds, with an error in the
  log each time, and its meeting stays `recording`; a wrong token does that to every one.
  Revisit with the first one: a limit, and a state that says so.
- The recorded meetings that ended with no track are never handed over, so each pass rules
  them out again. Revisit when that query shows among the slow ones: mark them settled.
- When the platform records meetings, with the hand-over linked in every stack, monolith 0034
  gets a dated note: meetings may be recorded.
