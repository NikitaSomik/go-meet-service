# Glossary

The words of Meet, as code, ADRs, the API and conversations use them. A name in the code
takes its words from here; a word under _Avoid_ is not used for that thing. A new term is
added here when it is settled, in the same pull request.

The words Meet shares with the monolith — user, workspace, member, role, permission, plan —
mean what the monolith's
[glossary](https://github.com/NikitaSomik/php-workspace-service/blob/main/GLOSSARY.md) says
and are not redefined here.

## Meetings

**Meeting**:
A video call inside one workspace, started by a member and joined by its members. It is
`open` until it ends, then `ended`: by its creator, when its minutes are up, when
LiveKit reports that its room has finished, or when nobody has joined it within 15 minutes.
_Avoid_: call (in code), conference, session, room

**Creator**:
The member who started a meeting; the only one who may end it.
_Avoid_: host, owner (of a meeting), organiser

**Participant**:
A member who has joined a meeting, as LiveKit knows them: one per user, by id. The one
place where a member is called a participant.
_Avoid_: attendee, guest, peer

**Room**:
LiveKit's side of a meeting: where its media flows. One per meeting, named by the
meeting's id, created on the first join.
_Avoid_: channel; room for the meeting itself

**Room entry**:
What a browser needs to enter a room: LiveKit's address and the LiveKit token of one user.
What a join answers.
_Avoid_: credentials, connection, ticket

**Recording**:
The audio of a meeting its creator chose to record: one file per participant's audio
track, written by LiveKit into the S3 storage and handed to Transcript once the meeting has ended.
_Avoid_: egress (outside the LiveKit adapter), capture, upload

**Recorded track**:
One participant's audio track of a recorded meeting, from its publishing to its file. It is
`waiting` until LiveKit records it, then `recording`, and ends as `finished`, with its file
and when that began, or `failed`. A participant who joins or publishes again has another one.
_Avoid_: egress (outside the LiveKit adapter), stream, participant's recording

**Hand-over**:
Giving Transcript the recording of a meeting that has ended, once every recorded track is
`finished` or `failed`: its files, whose they are, and the users whose track was lost. Meet
looks for those that are ready every ten seconds, beside the round. It is done when
Transcript has taken it, and never done again.
_Avoid_: upload, export, sending (the files stay in the storage)

**Recording state**:
Where the recording of a meeting stands: `recording` until it is handed over, `handed_over`,
or `empty` when the meeting ended with no recorded track.
_Avoid_: transcript status (that is Transcript's)

**Name (of a meeting)**:
What the creator called a meeting when starting it, if they did. Fixed for the meeting's life.
_Avoid_: title, subject, topic

**Recording choice**:
What the creator chose when starting a meeting: whether it is recorded and, if so, its
language, English, German or Ukrainian, or none, for Transcript to detect. Fixed for the
meeting's life.
_Avoid_: recording (that is the audio), recording settings, consent

**Limits**:
What the workspace's plan allows a meeting: how many participants and how many minutes.
Fixed when the meeting starts.
_Avoid_: quota, restrictions

**Out of time**:
An open meeting whose limit of minutes has passed since it started. Meet ends it and
closes its room. A meeting without limits is never out of time.
_Avoid_: expired, timed out, overdue

**Round**:
What Meet does by itself every ten seconds, and at once when an audio track to record is
published, one at a time: it ends the meetings out of time and those nobody has joined,
and sees the recorded tracks to their files.
_Avoid_: job, cron, poll, sweep

**Webhook**:
What LiveKit tells Meet about a room, signed with the API key Meet holds. Meet acts on two
kinds: `room_finished`, and `track_published` of an audio track.
_Avoid_: callback, event, notification

## Services

**Meet**:
This service.
_Avoid_: meeting service, video service

**Monolith**:
The Symfony application `php-workspace-service`, which owns users, workspaces, permissions
and plans.
_Avoid_: backend, main app, core, API (for the monolith)

**Transcript**:
The service `py-transcript-service`, which turns the recordings Meet hands over into text.
_Avoid_: transcription service, speech service

**Access**:
The monolith's answer about one member in one workspace: their permissions and the plan's
limits for a meeting. Meet keeps it for minutes and forgets it on the monolith's signal.
_Avoid_: authorisation, rights

**Signal (to forget)**:
A message from the monolith that a member's access, or a token, changed; it carries no
permissions, and Meet only forgets what it keeps.
_Avoid_: event (for this message), invalidation, sync

**Access token**:
The monolith's signed token in the `access_token` cookie, which names the user by id.
_Avoid_: JWT (for this token), session

**LiveKit token**:
The token Meet issues for one user to enter one room.
_Avoid_: access token (for this token), join token
