#!/usr/bin/env bash
# Brings Meet up beside the monolith in a Claude Code cloud session. Docker is installed
# there but not started, Docker Hub limits the session's address, and a build reaches the
# network only through the session's proxy, whose certificate the images do not trust: so
# images come through mirror.gcr.io, and Meet's image is built from its own Dockerfile with
# the proxy and its certificate added in front. Needs the monolith's stack running, from
# ../php-workspace-service. Idempotent: run it again at any time.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
if [ "${CLAUDE_CODE_REMOTE:-}" != true ]; then
  echo "Only for a Claude Code cloud session: it rewrites .env.local and Docker's settings. Locally, start it as SKILL.md says." >&2
  exit 1
fi
MONOLITH=../php-workspace-service
TRANSCRIPT=../py-transcript-service
CA_DIR=/root/.ccr
PROXY=${HTTPS_PROXY:-${https_proxy:-}}
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

mkdir -p /etc/docker
[ -f /etc/docker/daemon.json ] || echo '{"registry-mirrors":["https://mirror.gcr.io"]}' > /etc/docker/daemon.json
if ! docker info >/dev/null 2>&1; then
  (dockerd > /var/log/dockerd.log 2>&1 &)
  for _ in $(seq 30); do docker info >/dev/null 2>&1 && break; sleep 1; done
fi

if [ ! -f "$MONOLITH/config/jwt/public.pem" ] || ! docker network inspect workspace-network >/dev/null 2>&1; then
  echo "Start the monolith first: $MONOLITH/.claude/skills/run-workspace/cloud-up.sh" >&2
  exit 1
fi

sed "1a COPY --from=ccr ca-bundle.crt /etc/ssl/certs/ccr-ca-bundle.crt\nENV SSL_CERT_FILE=/etc/ssl/certs/ccr-ca-bundle.crt HTTPS_PROXY=$PROXY" \
  Dockerfile > "$WORK/Dockerfile"
docker build -q --network host --build-context ccr="$CA_DIR" -f "$WORK/Dockerfile" -t go-meet-service-meet . >/dev/null
docker tag go-meet-service-meet go-meet-service-migrate

{
  echo "ACCESS_TOKEN_PUBLIC_KEY=\"$(cat "$MONOLITH/config/jwt/public.pem")\""
  echo "MONOLITH_SERVICE_TOKEN=$(grep '^MEET_SERVICE_TOKEN=' "$MONOLITH/.env.local" | cut -d= -f2-)"
  echo "RECORDINGS_TOKEN=$(grep -s '^RECORDINGS_TOKEN=' "$TRANSCRIPT/.env.local" | cut -d= -f2- | grep . || openssl rand -hex 32)"
} > .env.local
docker compose -f compose.yaml -f compose.monolith.yaml up -d --wait --no-build --force-recreate meet livekit egress
