# go-meet-service

![CI](https://github.com/NikitaSomik/go-meet-service/actions/workflows/ci.yml/badge.svg)
![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)
![LiveKit](https://img.shields.io/badge/LiveKit-1.13-1F8CF9?logo=livekit&logoColor=white)
![golangci-lint](https://img.shields.io/badge/golangci--lint-v2-brightgreen)

Meet: the video meetings of a team workspace platform, a Go service beside the Symfony
monolith [php-workspace-service](https://github.com/NikitaSomik/php-workspace-service).
Members of a workspace start a meeting and join it; [LiveKit](https://livekit.io) carries
the audio and video between the browsers. Meet decides who may start a meeting, who may
join, how many and for how long, and keeps track of the meetings that ran. The media never
passes through it.

Like the monolith, the project is about the decisions behind it: each one is written down
with the alternatives that lost and what the choice costs.

## Decisions

Meet's own records are in [docs/adr](docs/adr/README.md):

| Question | Answer | Record |
|---|---|---|
| How does Meet use LiveKit? | Through a port in Meet's words, with one adapter on LiveKit's SDK; one room per meeting, created on the first join | [0001](docs/adr/0001-livekit-carries-the-media-behind-a-port.md) |
| When is a meeting over? | It is `open`, then `ended` for good: by its creator, by its time limit, when LiveKit reports that its room has finished, or 15 minutes after its start when nobody has joined | [0002](docs/adr/0002-a-meeting-is-open-then-ended.md) |
| How does the database change? | By SQL files built into the binary and applied by `meet migrate` before a new version serves; Meet does not migrate when it starts | [0003](docs/adr/0003-migrations-are-sql-files-applied-by-meet-migrate.md) |
| How often does Meet ask the monolith? | Once per access token and workspace in 15 minutes: Meet keeps the answer in memory and forgets it on the monolith's signal; 5 minutes while the signals are lost | [0004](docs/adr/0004-meet-keeps-a-members-access-in-memory-and-forgets-it-on-a-signal.md) |
| Is a meeting recorded? | When its creator chooses so: LiveKit then records each participant's audio, one file per audio track, into the platform's S3 storage, Meet keeps which file is whose and when it began, and hands the recording to Transcript once the meeting has ended, until Transcript takes it | [0005](docs/adr/0005-the-creator-may-record-a-meeting-and-meet-hands-the-recording-to-transcript.md) |
| Has a meeting a name? | When its creator gives one at its start, up to 200 characters on one line, fixed for its life; otherwise the answer says it has none | [0006](docs/adr/0006-a-meeting-may-have-a-name-given-at-its-start.md) |
| Which meetings does a member see? | Those of a workspace they may view, the last started first, all or only the open or ended ones, in the monolith's pages; the workspace is always named | [0007](docs/adr/0007-the-meetings-of-a-workspace-are-listed-for-whoever-may-view-it.md) |

The words are in the [glossary](GLOSSARY.md).

## Where Meet stands

```mermaid
flowchart LR
    browser -->|/api/v1/meetings| nginx
    nginx --> meet[Meet]
    nginx -->|everything else| monolith[Monolith]
    meet -->|what may this member do,<br>what does the plan allow| monolith
    meet --> db[(PostgreSQL<br>database meet)]
    meet -->|rooms, tokens| livekit[LiveKit]
    monolith -->|signals to forget| rabbitmq[RabbitMQ<br>exchange access_signals]
    rabbitmq -->|a queue of each instance| meet
    livekit -->|webhooks| meet
    livekit -->|tracks to record| egress[LiveKit Egress]
    meet -->|recordings of ended meetings| transcript[Transcript]
    egress -->|a file of each participant's audio track| s3[(S3 storage<br>of the platform)]
    browser -->|audio and video| livekit
```

- Meet is public behind the monolith's nginx and origin, so the browser's `access_token`
  cookie reaches it and there is no second login
  ([0034](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0034-meetings-run-in-a-separate-go-service.md)).
- It verifies the access token itself, with the monolith's public key
  ([0035](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0035-access-tokens-signed-with-rs256.md)).
- It owns no users, workspaces or plans: when a meeting starts, is listed, read, joined or
  ended by its creator, it asks the monolith what the member may do and what the plan allows,
  and refuses when the monolith does not answer
  ([0036](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0036-meet-asks-the-monolith-for-permissions-and-limits.md)).
  It asks `GET /internal/v1/workspaces/{id}/meeting-access` with its service token in
  `Authorization` and the member's access token in `Member-Access-Token`, so that the
  monolith takes the user from the token and refuses one logged out
  ([0045](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0045-the-meeting-access-endpoint-is-asked-with-the-members-access-token.md)).
  It keeps the answer in memory for up to 15 minutes and forgets it when the monolith
  signals that the member's access changed or ended, or that the token was logged out; while
  the signals are lost, for up to 5 minutes
  ([0004](docs/adr/0004-meet-keeps-a-members-access-in-memory-and-forgets-it-on-a-signal.md),
  [monolith 0044](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0044-a-change-of-access-is-announced-to-the-services-as-a-signal-to-forget.md)).
- Its tests' fakes of the monolith answer, and send, only the monolith's samples of the
  meeting-access endpoint and of the three signals, copied byte for byte with their schemas
  into `docs/messages/`, a test replacing only the values of fields a sample holds;
  `bin/compare-monolith-messages` compares the copy with the monolith's `main` in CI on
  each pull request, on a push to `main` and daily
  ([0046](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0046-a-signal-for-the-services-leaves-as-json-under-a-type-name-of-ours.md),
  [0050](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0050-an-internal-endpoints-answers-have-samples-the-services-fakes-answer-with.md)).

## What is here now

A member starts a meeting, members find it in the list, read it and join it, and it ends: when its creator ends
it, when its minutes are up, when everyone has left, or when nobody has joined it within 15
minutes.

| Endpoint | What it does |
|---|---|
| `POST /api/v1/meetings` | Starts a meeting in the workspace of `{"workspace_id": "…"}` for a member who holds `host_meetings`, with the plan's limits fixed at that moment: `201`. With `"recorded": true` the creator chooses to record it, and may give its language, `"language": "en"`, `"de"` or `"uk"`. `"name": "Weekly sync"` says what it is about, for whoever finds it later; without one it has none. All are fixed for the meeting's life |
| `GET /api/v1/meetings?filter[workspace_id]=…` | Lists the meetings of a workspace to a member of it, the last started first: `200`. `filter[status]` takes only the `open` or the `ended` ones; `page[number]` and `page[size]` turn the pages, 20 meetings each unless asked otherwise. A parameter that is wrong or empty, or no workspace: `422`; a query that cannot be decoded: `400` |
| `GET /api/v1/meetings/{id}` | Gives the meeting to a member of its workspace, with its name, whether it is recorded, its language and where its recording stands: `200` |
| `POST /api/v1/meetings/{id}/join` | Lets a member of the meeting's workspace into its room: `200` with LiveKit's address and a LiveKit token of that user for that room, good for ten minutes, and whether the meeting is recorded, its language and where its recording stands, so that the page tells the participant before they enter. The first join opens the room, bounded by the meeting's limit of participants |
| `POST /api/v1/meetings/{id}/end` | Ends the meeting for its creator: `204`, its room closed in LiveKit, which disconnects whoever is in it, and the meeting `ended` for good |
| `POST /internal/v1/livekit/webhook` | Takes LiveKit's webhooks, by their signature and without a cookie: a signed `room_finished` ends the meeting of that room, a signed `track_published` of an audio track in a recorded meeting stores the track to be recorded, anything else signed changes nothing, all `200`; one that is signed and cannot be read is `400`. Outside `/api`, so not reachable through nginx |
| `GET /health` | `200` when the database answers, `503` when it does not |

Meet keeps the monolith's answer about a member's access token in a workspace in memory: 15
minutes when the member may do something, 30 seconds when the user is not a member or the
workspace does not exist, and never past the token's expiry. A second device of the member
has a token of its own and gets an answer of its own. Requests that miss the same token at
the same moment wait for one call to the monolith. An answer the monolith did not give, or
a token it refused, is not kept, and an answer kept before the monolith went down serves
until it expires. Expired answers are swept once a minute.

Meet reads the monolith's signals from RabbitMQ, on a queue of each instance's own bound to
the fanout exchange `access_signals`. A member removed from a workspace, one who left it or
whose role changed (`workspace.membership_ended`, `workspace.member_permissions_changed`)
loses every answer kept for them in that workspace, and a token logged out
(`auth.logged_out`) every answer kept for it, so the next request asks the monolith again
within seconds of the change. An answer asked before a signal and returned after it is
handed to the requests that waited for it and not kept. A message Meet cannot read is
logged and forgets nothing. While RabbitMQ is down, or the connection is lost, Meet goes on
serving: every answer kept is cut to 5 minutes from the loss, new ones are kept 5 minutes,
and Meet reconnects after a random delay below 5 seconds, a bound that doubles with each
attempt up to a minute until a connection holds a minute, forgets every answer kept, and
then reads again. A member
removed while in a meeting stays in its room; their next start, list, read or join is refused.

A meeting with a limit of minutes is ended by Meet when they are up, counted from its
start, and its room is closed. Meet looks for such meetings every ten seconds and once
when it starts, so a meeting ends at most ten seconds late, and one that ran out while Meet
was down ends at the start; while LiveKit does not answer it may be some seconds more. A
meeting without limits ends by its creator or when LiveKit closes its room, which it does
once everyone has left.

A meeting nobody has joined within 15 minutes of its start is ended by the same round, with
limits or without. LiveKit is not asked: there is no room before the first join.

The same round, every ten seconds and at once when a participant's audio track appears in a
recorded meeting, sees each such track to its file. A track is `waiting` until LiveKit
records it; when LiveKit refuses or does not answer within 5 seconds, the next round tries
again, unless LiveKit's list shows that the recording started all the same. Then it
is `recording` until LiveKit's list says how it ended: `finished`, with the file's key and
the moment its audio begins, about a second after the track appeared, or `failed`. A track
is `failed` too when its meeting ends before LiveKit recorded it, and when LiveKit still
records it ten minutes after its meeting ended; Meet logs each one with the reason. The file
is `recordings/<meeting>/<track>.ogg` in the bucket `recordings`.

Every ten seconds too, beside the round so that a slow Transcript holds back neither a
meeting's end nor a recording's start, Meet hands over the recording of each meeting that
has ended, has a track and has none still `waiting` or `recording`: `POST /internal/v1/recordings` on Transcript, with the
files, whose they are and when each began, and the users with a `failed` track. A meeting
whose tracks all failed is handed over too, one with no track at all never. Transcript has 3
seconds to answer. Only its `202` counts: Meet keeps when it came and does not hand
that recording over again; after anything else it tries again ten seconds later, for as long
as it takes. When Transcript is not there, the rest waits for the next try, which begins
with another recording; when Transcript refuses one, Meet logs what it said and goes on to
the others.

`recording_state` of a meeting tells its page whether to wait for a transcript: `recording`
from the start until Transcript has taken the recording, then `handed_over`; `empty` when
the meeting ended with no audio track, unless LiveKit tells of one late; `null` when it is not recorded.

The meeting endpoints are described in [docs/openapi.json](docs/openapi.json), written by
hand: the standard library's router generates none. They refuse the way the monolith does,
with a JSON:API error document:

| Status | When |
|---|---|
| `401` | No `access_token` cookie, or a token that is expired, forged or not signed with RS256, or one the monolith refuses, such as a token logged out; such a token gets `404` for a meeting that does not exist, which Meet looks for before it asks the monolith. For a webhook: one that LiveKit's key did not sign |
| `403` | A member without `host_meetings` starts a meeting, or a member ends a meeting someone else started. Or a start, join or end sent by a page of another origin: its `Origin` header is present and is not `APPLICATION_ORIGIN`; the error names the header in `source.header`, and the monolith is not asked |
| `404` | The workspace or the meeting does not exist, or the user is not a member of it; the two are not told apart |
| `405` | A path of the API asked with a method it does not take; `Allow` names the one it takes |
| `409` | A member joins a meeting that has ended, or its creator ends it again |
| `422` | `workspace_id` is missing, empty or not a UUID; `name` shows nothing, such as an empty one or one of only spaces, is longer than 200 characters, or has line breaks, other control characters or changes of text direction; `recorded` is not a boolean; `language` is empty, not one of `en`, `de`, `uk`, or given without `"recorded": true`. Fields of a wrong type are answered alone, all of them; only when every type is right are the values checked, every wrong one with its pointer. In the list, a parameter the endpoint knows that is empty or wrong, or no `filter[workspace_id]`, every wrong one by its name |
| `503` | The monolith is down, slow (2 seconds) or answers something unexpected, such as a refusal of Meet's own service token, when Meet keeps no answer about the member: Meet never guesses a permission. Or LiveKit does not open the room of a first join, or close the room of an end, within 2 seconds: the meeting stays as it was and the request may be sent again. Or a join or an end has waited 3 seconds for another one that holds the meeting |

Meet is configured by environment variables only. Each is required, and a missing one
stops Meet at start with a message that names it:

| Variable | What it is |
|---|---|
| `LISTEN_ADDR` | The address Meet listens on, such as `:8080` |
| `DATABASE_URL` | Meet's PostgreSQL database, `postgres://user:password@host:5432/meet` |
| `ACCESS_TOKEN_PUBLIC_KEY` | The monolith's public key for access tokens: the key itself in PEM, not a path to it |
| `MONOLITH_URL` | Where Meet reaches the monolith's internal endpoints, such as `http://nginx:8080`. The service token and the member's access token cross this hop, so plain `http` only on a private network that nothing but Meet and the monolith reaches; `https` anywhere else |
| `MONOLITH_SERVICE_TOKEN` | What Meet presents there; the monolith holds the same value as `MEET_SERVICE_TOKEN` |
| `LIVEKIT_URL` | Where Meet reaches LiveKit's API, such as `http://livekit:7880` |
| `LIVEKIT_PUBLIC_URL` | Where a browser reaches LiveKit, which a member who joins is told, such as `wss://livekit.example.com` |
| `LIVEKIT_API_KEY` | The key Meet signs LiveKit tokens and its calls to LiveKit with, and LiveKit its webhooks |
| `LIVEKIT_API_SECRET` | The secret of that key |
| `APPLICATION_ORIGIN` | The origin of the application's pages, as a browser writes it in the `Origin` header, such as `https://app.example.com`: the address the browser opens the monolith's front at. A start, join or end from any other origin is refused |
| `RABBITMQ_URL` | The RabbitMQ the monolith sends its signals to, with Meet's credentials, such as `amqp://meet:password@rabbitmq:5672/%2f`; `amqps` over TLS. No query or fragment. Meet starts without it reachable and keeps reconnecting |
| `ACCESS_SIGNALS_EXCHANGE` | The fanout exchange of the monolith's signals, `access_signals` |
| `TRANSCRIPT_URL` | Where Meet reaches Transcript's internal endpoints, such as `http://transcript:8080`. The token crosses this hop, so plain `http` only on a private network, as for `MONOLITH_URL`. Meet starts and serves without it reachable |
| `RECORDINGS_TOKEN` | What Meet presents there; Transcript holds the same value under the same name |

`meet migrate` brings the database to the newest migration and needs only `DATABASE_URL`.

## Run it

Docker runs Meet, its PostgreSQL and LiveKit in dev mode, with LiveKit's built-in dev key
set in `compose.yaml`, which also sets `APPLICATION_ORIGIN` to `http://localhost`, where a
browser opens the monolith's front behind its nginx, and `ACCESS_SIGNALS_EXCHANGE`. The rest,
about the monolith and Transcript, comes from `.env.local`, which git ignores, and from
`compose.monolith.yaml`.

Alone, for the tests and for Meet's own work:

```sh
make up
curl -i http://127.0.0.1:8081/health
```

Without `.env.local` the database and LiveKit still run, which is all the tests need, and
Meet keeps restarting with a log line that names the missing variables.

With the monolith, behind its nginx, so that a browser reaches Meet at
`http://localhost/api/v1/meetings` with its cookie: start the monolith's stack first, from
[php-workspace-service](https://github.com/NikitaSomik/php-workspace-service) checked out
beside this repository, then

```sh
{
  echo "ACCESS_TOKEN_PUBLIC_KEY=\"$(cat ../php-workspace-service/config/jwt/public.pem)\""
  echo "MONOLITH_SERVICE_TOKEN=$(grep '^MEET_SERVICE_TOKEN=' ../php-workspace-service/.env.local | cut -d= -f2-)"
  echo "RECORDINGS_TOKEN=$(grep -s '^RECORDINGS_TOKEN=' ../py-transcript-service/.env.local | cut -d= -f2- | grep . || openssl rand -hex 32)"
} > .env.local
make up-with-monolith
```

`make up-with-monolith` adds `compose.monolith.yaml`, which joins `meet` to the monolith's
network, `workspace-network`, where its nginx finds it, and sets
`MONOLITH_URL` to port 8080 of that nginx, the only port where it answers the internal
endpoints, `RABBITMQ_URL` to the monolith's RabbitMQ, and `TRANSCRIPT_URL` to a Transcript
named `transcript` on that network. Both stacks have a `db`, so Meet
reaches its own as `meet-db`: on two networks a bare `db` could be either. Stop Meet before
the monolith, whose network cannot be removed while `meet` is on it, and run
`make up-with-monolith` again after the monolith's stack is recreated.

`RECORDINGS_TOKEN` is the one of
[py-transcript-service](https://github.com/NikitaSomik/py-transcript-service) checked out
beside this repository. Without Transcript it is a random one: Meet works, and the
recordings stay `recording` until a Transcript with the same token takes them.

It also starts LiveKit Egress, which records, and the Redis through which LiveKit gives it
work. Egress runs only there, because the S3 storage it writes to is in the monolith's stack
([monolith 0054](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0054-one-s3-storage-serves-the-platform-from-the-monoliths-compose.md)),
and joins both networks; the Redis is `livekit-redis`, since the monolith has a `redis`. The
storage's address and key are in Egress's configuration alone: Meet has neither.

LiveKit is told two things in `compose.yaml`, and needs both wherever it runs: to send its
webhooks to Meet's `/internal/v1/livekit/webhook`, signed with the key Meet holds, and not
to create rooms by itself (`room.auto_create: false`), so that a LiveKit token still good
does not bring back the room of a meeting that has ended. Locally it also gives browsers
`127.0.0.1` as the address of its media (`--node-ip`), where its ports are published: a
browser on macOS cannot reach a container's address. Egress, in a container of its own,
cannot reach that one, so LiveKit also gives the address it has on Docker's network
(`rtc.advertise_internal_ip`); without it every recording is aborted.

`make up` applies the migrations before Meet starts.

| Service | Address on the host | Change the port with |
|---|---|---|
| Meet | `127.0.0.1:8081` | `MEET_HOST_PORT` |
| PostgreSQL, database `meet` | `127.0.0.1:5433` | `POSTGRES_HOST_PORT` |
| LiveKit | `127.0.0.1:7880` | `LIVEKIT_HOST_PORT` |

## Work on it

Go runs on the host, at the version `go.mod` names; the tests need the database of
`make up` and migrate it themselves. Their meetings start a century from now: the Meet of
`make up` shares that database and ends, by its own clock, whatever has run out of time.

```sh
make test      # the tests, with the race detector
make verify    # everything CI runs: formatting, vet, golangci-lint, govulncheck, tests
make help      # the other targets
```

CI runs the same checks on every pull request and builds the image.
