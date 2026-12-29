#!/usr/bin/env bash
# Drives Meet through the monolith's nginx as a browser would: two users of the monolith,
# a workspace, a meeting started, listed, read, joined and ended, and the other user refused it.
# Prints each step; exits 1 at the first unexpected status.
set -euo pipefail
BASE=${BASE:-http://localhost}
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

expect() {
  local want=$1 step=$2
  shift 2
  local got
  got=$(curl -s -o "$WORK/body" -w '%{http_code}' -H 'Content-Type: application/json' -H "Origin: $BASE" "$@")
  echo "$step: $got"
  if [ "$got" != "$want" ]; then
    echo "expected $want, got: $(head -c 500 "$WORK/body")" >&2
    exit 1
  fi
}
id_of_body() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["data"]["id"])' "$WORK/body"; }

# The monolith lets an address register ten users an hour, so each run logs in the same two
# users and registers them only when they do not exist yet.
for who in host stranger; do
  credentials="{\"name\":\"Smoke $who\",\"email\":\"smoke-$who@example.com\",\"password\":\"correct-horse-battery-staple\"}"
  status=$(curl -s -o /dev/null -w '%{http_code}' -c "$WORK/$who" -H 'Content-Type: application/json' -d "$credentials" "$BASE/api/v1/auth/login")
  if [ "$status" != 204 ]; then
    expect 201 "register $who in the monolith" -d "$credentials" "$BASE/api/v1/auth/register"
    expect 204 "log in $who" -c "$WORK/$who" -d "$credentials" "$BASE/api/v1/auth/login"
  else
    echo "log in $who: 204"
  fi
done

expect 201 "create a workspace" -b "$WORK/host" -d '{"name":"Ærøskøbing"}' "$BASE/api/v1/workspaces"
workspace=$(id_of_body)
expect 201 "start a meeting" -b "$WORK/host" -d "{\"workspace_id\":\"$workspace\"}" "$BASE/api/v1/meetings"
meeting=$(id_of_body)
expect 200 "read the meeting" -b "$WORK/host" "$BASE/api/v1/meetings/$meeting"
expect 200 "list the workspace's open meetings" -g -b "$WORK/host" "$BASE/api/v1/meetings?filter[workspace_id]=$workspace&filter[status]=open"
expect 200 "join the meeting" -b "$WORK/host" -X POST "$BASE/api/v1/meetings/$meeting/join"
expect 404 "the stranger reads the meeting" -b "$WORK/stranger" "$BASE/api/v1/meetings/$meeting"
expect 404 "the stranger lists them" -g -b "$WORK/stranger" "$BASE/api/v1/meetings?filter[workspace_id]=$workspace"
expect 404 "the stranger starts one in the workspace" -b "$WORK/stranger" -d "{\"workspace_id\":\"$workspace\"}" "$BASE/api/v1/meetings"
expect 204 "end the meeting" -b "$WORK/host" -X POST "$BASE/api/v1/meetings/$meeting/end"
echo "workspace $workspace, meeting $meeting"
