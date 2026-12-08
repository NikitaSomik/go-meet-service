# 0004. Meet keeps a member's access in memory for minutes, and forgets it on the monolith's signal

- Status: proposed
- Date: YYYY-MM-DD — when the decision reached `main`, taken from git history
- Implemented in: #10 (step 1), #12 (keys)

## Context

Meet asks the monolith for a member's access on every start, read and join
([monolith 0036](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0036-meet-asks-the-monolith-for-permissions-and-limits.md)),
so the monolith's load and latency follow every request Meet takes. The monolith's records
[0043](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0043-the-services-keep-a-members-access-for-minutes-instead-of-asking-on-every-request.md),
[0044](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0044-a-change-of-access-is-announced-to-the-services-as-a-signal-to-forget.md)
and
[0045](https://github.com/NikitaSomik/php-workspace-service/blob/main/docs/adr/0045-the-meeting-access-endpoint-is-asked-with-the-members-access-token.md)
decide what the services may keep, for how long, and which signals make them forget it.
This record decides how Meet does it. The domain asks for access through the `Access` port,
and `monolith.Access` answers it over HTTP within 2 seconds.

## Decision

- **A package of its own, `accesscache`, implements `meeting.Access` around another
  `meeting.Access`**, the monolith's adapter. The domain, its port and `httpapi` do not
  change; `cmd/meet` wires the cache in front of the adapter.
- **Answers live in a map in Meet's memory, guarded by a mutex**: 5 minutes for an answer
  with permissions and 30 seconds for one without, and, once keys are tokens (step 2),
  never past the token's expiry. The clock is passed in, so tests move time instead of
  sleeping.
- **Concurrent misses for the same key wait for one call** to the monolith
  (`golang.org/x/sync/singleflight`, already in `go.sum` as an indirect dependency of the
  Go team's module, made direct here).
- **A failed call is not kept.** `ErrAccessUnknown` reaches the domain as today, and the
  request is refused with `503`.
- **Expired answers are swept once a minute** by a goroutine that the cache owns; `cmd/meet`
  stops it and waits for it on shutdown.
- **Signals (step 2).** A consumer in a package of its own, `accesssignals`, reads Meet's
  own queue on the monolith's fanout exchange and tells the cache to forget a member in a
  workspace, or a token. Each forget raises a generation counter, so that an answer asked
  before the signal and returned after it is not stored. While the consumer is
  disconnected, no answer lives more than 5 minutes; it reconnects after a random delay and
  empties the cache before it reads. RabbitMQ is reached with `github.com/rabbitmq/amqp091-go`, a new
  dependency agreed with this record. With signals, an answer with permissions lives 15
  minutes.
- **Keys (step 2).** Once the endpoint is asked with the member's access token (monolith
  0045), the port takes the token instead of the user id, and answers are kept per token and
  workspace.

## Alternatives considered

- **The cache inside `monolith.Access`.** One package fewer, but the HTTP adapter would mix
  transport with keeping time, and its tests would need a fake clock and a fake server at
  once.
- **A cache in the domain package.** The domain would learn about expiry and signals, which
  are about the monolith being far away, not about meetings.
- **A circuit breaker in front of the monolith.** Misses would fail at once while the
  monolith is down instead of after 2 seconds. Not needed now: singleflight keeps one call
  per key, and misses are few. Revisit when goroutines waiting on the monolith pile up in
  an outage.
- **Redis owned by Meet, shared by its instances.** Misses would not multiply with
  instances, at the price of a container on the request path. Revisit at more than five
  instances of Meet, as monolith 0043 says.
- **A hand-written single-flight group.** No dependency change, but twenty lines of
  concurrency code to test, for what a module of the Go team already does.

## Consequences

- A request whose answer is kept costs no call to the monolith; a member's first request in
  a workspace, and the first after each refresh of their token once keys are tokens, costs
  one.
- A removed member keeps their access in Meet for up to 5 minutes until signals exist, and
  for seconds after.
- Meet runs one more goroutine, the sweep, and with step 2 a RabbitMQ connection, each with
  an owner that stops it.
- Tests cover: a hit and a miss; two concurrent misses making one call; a refusal kept 30
  seconds and an answer kept 5 minutes; a failure not kept; with step 2, a signal while a
  call is in flight, a disconnect that shortens answers to 5 minutes, and a reconnect
  that empties the cache.
