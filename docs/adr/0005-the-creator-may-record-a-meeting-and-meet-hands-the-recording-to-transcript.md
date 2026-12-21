# 0005. The creator may record a meeting: LiveKit records each participant's audio into the S3 storage, and Meet hands the recording to Transcript

- Status: proposed
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #PR

## Context

The first version of meetings had no recording
([monolith 0034](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0034-meetings-run-in-a-separate-go-service.md)).
Transcripts of meetings are next, made by a third service, Transcript, which transcribes
each participant's audio on its own so that every phrase names who said it
([py-transcript-service 0003](https://github.com/NikitaSomik/py-transcript-service/blob/main/docs/adr/0003-a-transcript-belongs-to-its-meeting.md)).

LiveKit records with Egress. Per LiveKit's documentation, a track egress exports one track;
an Opus audio track is re-encoded as stereo Opus in an OGG file, uploaded to the storage
configured, any S3-compatible one included (with path-style addressing). LiveKit
reports the end of an egress with the signed `egress_ended` webhook, with its status and
the file's location. Per LiveKit's documentation, webhooks are best-effort: each is tried
several times and then abandoned, duplicates happen, and they are delivered in order, so a
webhook that is refused holds back every later one until LiveKit gives up on it
([0002](0002-a-meeting-is-open-then-ended.md) said "at least once"). LiveKit's API lists a
room's egresses with their status. LiveKit's knowledge base says that when the
upload to storage fails, the recording is lost; the backup bucket that saves it exists on
LiveKit Cloud only.

## Decision

- **The creator chooses, when starting a meeting, whether it is recorded**, and may give
  its language (English, German or Ukrainian). Both are stored with the meeting and fixed
  for its life, as its limits are.
- **Participants are told before they enter**: the meeting's answer to a read and to a join
  says that it is recorded, and the page shows it.
- **Only audio is recorded, one track egress per participant's audio track**, into the
  recordings bucket of the S3 storage, which Meet and Transcript reach through the S3 API
  only; development runs RustFS
  ([py-transcript-service 0011](https://github.com/NikitaSomik/py-transcript-service/blob/main/docs/adr/0011-recordings-are-kept-in-s3-storage-run-by-rustfs-in-development.md)). When LiveKit reports `track_published` for an audio track in
  the room of a recorded meeting, Meet stores the track as `waiting` and answers `200` at
  once; the round below starts its egress, and tries again on its next pass while LiveKit
  refuses. A track has at most one recording, by its id, so a webhook that comes twice
  stores nothing more.
- **Meet's port for LiveKit gains recording a track and listing a room's egresses**, and
  reads `track_published` and `egress_ended` from the webhook; no LiveKit type leaves its
  adapter ([0001](0001-livekit-carries-the-media-behind-a-port.md)).
- **A track's recording is `waiting`, `recording`, then `finished` with its file's key or
  `failed`**, from `egress_ended`. A webhook answers `200` whatever Meet makes of it, so
  that no refusal holds back the webhooks behind it. A track not ended ten minutes after its
  meeting ended is checked against LiveKit's list of egresses, so that a lost
  `egress_ended` loses nothing; only one LiveKit does not report finished counts as
  `failed`.
- **Meet hands the recording to Transcript once the meeting is `ended` and none of its
  tracks is still `recording`**: `POST /internal/v1/recordings` on Transcript, with a
  service token, the meeting's and the workspace's ids, the language, the `finished`
  tracks (user id, key, start) and the users whose track `failed`. A meeting whose tracks
  all failed is handed over all the same, so that its page can say so.
  A recorded meeting that ended with no track at all is not handed over: the meeting's
  answer says its recording is `empty`, and while it is not settled `recording`, then
  `handed_over`, so that the page knows whether to wait for a transcript.
- **The round that keeps the time limit, every ten seconds, also starts the egresses of
  `waiting` tracks and hands over** the meetings that are ready and not handed over yet, and keeps trying until Transcript answers `202`.
  When it was handed over is stored with the meeting.

## Alternatives considered

- **One mixed audio track for the room (an audio-only room composite).** One file and one
  egress per meeting, but Transcript would not know who said what.
- **Participant egress, audio and video of a participant.** It is transcoded and records
  video nobody transcribes.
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

## Consequences

- An Egress service runs beside LiveKit, and the S3 storage (RustFS) beside both; the recordings bucket is
  written by Egress and emptied by Transcript.
- A failed upload loses that participant's track: the transcript has the others' phrases
  only. Revisit with the first lost track: Egress writing to a local volume first, or
  LiveKit Cloud's backup.
- A recorded meeting costs Meet one more table, two more webhooks and a hand-over that it
  owes until Transcript takes it.
- A `track_published` that LiveKit abandons leaves its track unrecorded, and nothing notices.
  Revisit with the first such track: the round could compare a recorded room's
  participants with its tracks.
- When this is implemented, monolith 0034 gets a dated note: meetings may be recorded, and
  [0002](0002-a-meeting-is-open-then-ended.md) gets one: webhooks are best-effort, not
  delivered at least once.
