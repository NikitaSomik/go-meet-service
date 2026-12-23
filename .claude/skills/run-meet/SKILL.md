---
name: run-meet
description: Start Meet beside the monolith and drive a meeting over HTTP through the monolith's nginx - start, read, join, end, a refused stranger - locally or in a Claude Code cloud session. Use to see a change working in the running service, for /run and /verify.
---

# Run Meet

Meet alone answers only `/health` usefully: every meeting request needs the monolith's
access token and its internal endpoint. So Meet runs beside the monolith, from
[php-workspace-service](https://github.com/NikitaSomik/php-workspace-service) checked out
in `../php-workspace-service`, and is driven through the monolith's nginx on
`http://localhost`, which sends `/api/v1/meetings` to Meet. Meet's own port is
`127.0.0.1:8081`.

## Start

The monolith first, as its run skill says
(`../php-workspace-service/.claude/skills/run-workspace/SKILL.md`), with
`MEET_SERVICE_TOKEN` in its `.env.local`.

Locally, as the README's "Run it" says:

```sh
{
  echo "ACCESS_TOKEN_PUBLIC_KEY=\"$(cat ../php-workspace-service/config/jwt/public.pem)\""
  echo "MONOLITH_SERVICE_TOKEN=$(grep '^MEET_SERVICE_TOKEN=' ../php-workspace-service/.env.local | cut -d= -f2-)"
  echo "RECORDINGS_TOKEN=$(grep -s '^RECORDINGS_TOKEN=' ../py-transcript-service/.env.local | cut -d= -f2- | grep . || openssl rand -hex 32)"
} > .env.local
make up-with-monolith
```

In a cloud session (`CLAUDE_CODE_REMOTE=true`) the image cannot be built as it is: Docker
is not started, Docker Hub limits the session's address, and the build reaches the network
only through the session's proxy. Run instead, from the repository root:

```sh
.claude/skills/run-meet/cloud-up.sh
```

It starts Docker with `mirror.gcr.io` as its registry mirror, builds Meet's image from its
own Dockerfile with the proxy and its certificate added in front, writes `.env.local` from
the monolith's and Transcript's and starts Meet on the monolith's network. It stops with a
message when the monolith is not running, and refuses to run outside a cloud session, where
it would overwrite a local `.env.local` and Docker's settings.

Ready for meetings means `curl -i http://127.0.0.1:8081/health` answers `200`. It says nothing
of Egress and the storage: that Meet records is seen by recording a track, as below.

## Drive it

```sh
.claude/skills/run-meet/smoke.sh
```

It logs in two users of the monolith, `smoke-host@example.com` and
`smoke-stranger@example.com`, registering them on the first run, creates a workspace,
starts a meeting, reads, joins and ends it, and checks that the second user gets `404` for
the meeting and for starting one in that workspace. Each step prints its status; the script exits `1` at the
first unexpected one, with the body.

For the change at hand, add the requests that reach it, in the same way: through
`http://localhost`, with the cookie jar of a user logged in at the monolith, `Content-Type:
application/json`, and `Origin: http://localhost` on a request that changes something.
LiveKit runs in dev mode on `ws://localhost:7880`; joining answers its URL and a token, but
no media flows without a client. To see a recording, start the meeting with
`"recorded": true` and publish audio with that token through LiveKit's Go SDK
(`lksdk.ConnectToRoomWithToken`, then `PublishTrack`); the track is a row of
`recorded_tracks` in Meet's database and its file an object of the bucket `recordings` on
`http://127.0.0.1:9000`. Once the meeting has ended, Meet hands it to Transcript at
`http://transcript:8080` and the meeting reads `"recording_state": "handed_over"`. For that,
start Transcript as its run skill says, before Meet so that Meet takes its token, and give it
that name:

```sh
docker network disconnect workspace-network py-transcript-service-api-1
docker network connect --alias transcript workspace-network py-transcript-service-api-1
```

## Stop

```sh
docker compose -f compose.yaml -f compose.monolith.yaml down
```

`make down` leaves Egress and its Redis running: it does not read `compose.monolith.yaml`.

Stop Meet before the monolith: the monolith's network cannot be removed while `meet` is on
it. Never `docker compose down -v`: it deletes the database.

## When it fails

- `502` from nginx on `/api/v1/meetings`: Meet is not on `workspace-network`; start it
  with `make up-with-monolith`, not `make up`.
- `503` from Meet: it cannot reach the monolith's internal endpoint, or its
  `MONOLITH_SERVICE_TOKEN` differs from the monolith's `MEET_SERVICE_TOKEN`.
- A recording that stays `recording` after its meeting ended: Meet's log says what Transcript
  answered; `401` there is another `RECORDINGS_TOKEN` than Transcript's.
- `401` from Meet with a valid login: `ACCESS_TOKEN_PUBLIC_KEY` is not the monolith's
  current `config/jwt/public.pem`.
