# go-meet-service

![CI](https://github.com/NikitaSomik/go-meet-service/actions/workflows/ci.yml/badge.svg)

Meet: the video meetings of a task tracker, a Go service beside the Symfony monolith
[symfony-todo-app](https://github.com/NikitaSomik/symfony-todo-app). Members of a workspace
start a meeting and join it; [LiveKit](https://livekit.io) carries the audio and video
between the browsers. Meet decides who may start a meeting, who may join, how many and for
how long, and keeps track of the meetings that ran. The media never passes through it.

Like the monolith, the project is about the decisions behind it: each one is written down
with the alternatives that lost and what the choice costs.

## Decisions

Meet's own records are in [docs/adr](docs/adr/README.md):

| Question | Answer | Record |
|---|---|---|
| How does Meet use LiveKit? | Through a port in Meet's words, with one adapter on LiveKit's SDK; one room per meeting, created on the first join | [0001](docs/adr/0001-livekit-carries-the-media-behind-a-port.md) |
| When is a meeting over? | It is `open`, then `ended` for good: by its creator, by its time limit, or when LiveKit reports that its room has finished | [0002](docs/adr/0002-a-meeting-is-open-then-ended.md) |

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
    livekit -->|webhooks| meet
    browser -->|audio and video| livekit
```

- Meet is public behind the monolith's nginx and origin, so the browser's `access_token`
  cookie reaches it and there is no second login
  ([0034](https://github.com/NikitaSomik/symfony-todo-app/blob/main/docs/adr/0034-meetings-run-in-a-separate-go-service.md)).
- It verifies the access token itself, with the monolith's public key
  ([0035](https://github.com/NikitaSomik/symfony-todo-app/blob/main/docs/adr/0035-access-tokens-signed-with-rs256.md)).
- It owns no users, workspaces or plans: when a meeting starts and when someone joins, it
  asks the monolith what the member may do and what the plan allows, and refuses when the
  monolith does not answer
  ([0036](https://github.com/NikitaSomik/symfony-todo-app/blob/main/docs/adr/0036-meet-asks-the-monolith-for-permissions-and-limits.md)).

## What is here now

The skeleton: the service starts, answers `GET /health`, and runs with its database and
LiveKit in Docker. The meeting endpoints come next.

- `GET /health` answers `200` when the database answers and `503` when it does not.
- Meet is configured by environment variables only. Each is required, and a missing one
  stops Meet at start with a message that names it:

  | Variable | What it is |
  |---|---|
  | `LISTEN_ADDR` | The address Meet listens on, such as `:8080` |
  | `DATABASE_URL` | Meet's PostgreSQL database, `postgres://user:password@host:5432/meet` |

## Run it

Docker runs Meet, its PostgreSQL and LiveKit in dev mode:

```sh
make up
curl -i http://127.0.0.1:8081/health
```

| Service | Address on the host | Change the port with |
|---|---|---|
| Meet | `127.0.0.1:8081` | `MEET_HOST_PORT` |
| PostgreSQL, database `meet` | `127.0.0.1:5433` | `POSTGRES_HOST_PORT` |
| LiveKit | `127.0.0.1:7880` | `LIVEKIT_HOST_PORT` |

## Work on it

Go runs on the host, at the version `go.mod` names; the tests need the database of
`make up`.

```sh
make test      # the tests, with the race detector
make verify    # everything CI runs: formatting, vet, golangci-lint, govulncheck, tests
make help      # the other targets
```

CI runs the same checks on every pull request and builds the image.
