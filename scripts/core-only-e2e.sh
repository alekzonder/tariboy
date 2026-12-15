#!/usr/bin/env bash
# Exercise a fresh core bundle, including recovery with a new runtime.
set -euo pipefail

cd "$(dirname "$0")/.."
. scripts/test-image-fixture.sh
root="$(mktemp -d /tmp/tbc-core.XXXXXXXX)"
pid=""
stop_daemon() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" || true
    pid=""
  fi
}
trap 'stop_daemon; rm -rf -- "$root"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

bin="$root/bin"
source="$root/image"
make_core_image_fixture "$source"
mkdir "$bin" "$root/home" "$root/tools"
make BINDIR="$bin" build-core
shopt -s dotglob
entries=("$bin"/*)
[[ ${#entries[@]} == 4 ]] || fail "unexpected build contents: ${entries[*]}"
for program in tariboyd tariboy tariboy-shim tariboy-mail; do
  [[ -f "$bin/$program" && -x "$bin/$program" && ! -L "$bin/$program" ]] || fail "missing core binary $program"
done

# Allow only the stub and host prerequisites. Skip the login shell PATH probe.
for tool in bash sh head sleep curl jq git python3; do
  path="$(type -P "$tool")" || fail "missing host tool $tool"
  ln -s "$path" "$root/tools/$tool"
done
isolated=(env -i HOME="$root/home" PATH="$bin:$root/tools" TARIBOY_BASE_DIR="$root/base"
  TARIBOY_SHELL_ENV=1 TARIBOY_NO_AUTOSTART=1 TARIBOY_ONBOARDING=off TARIBOY_MODULES=off
  TARIBOY_SHIM_BIN="$bin/tariboy-shim" TARIBOY_STUB_HARNESS="$PWD/scripts/stub-harness.sh")
cd "$root"
cli() { "${isolated[@]}" TARIBOY_RUNTIME_DIR="$runtime" "$bin/tariboy" --socket "$socket" --json "$@"; }

wait_json() {
  local description=$1 filter=$2 deadline=$((SECONDS+30)) result=""
  shift 2
  while (( SECONDS < deadline )); do
    kill -0 "$pid" 2>/dev/null || fail "daemon exited waiting for $description"
    if [[ -S "$socket" ]] && result="$(cli "$@")" && jq -e "$filter" <<<"$result" >/dev/null; then
      echo "$result"
      return
    fi
    sleep 0.1
  done
  fail "timeout waiting for $description ($*): $result"
}

start_daemon() {
  runtime="$(mktemp -d "$root/run.XXXXXXXX")"
  socket="$runtime/tariboyd.sock"
  "${isolated[@]}" TARIBOY_RUNTIME_DIR="$runtime" "$bin/tariboyd" --modules=off --http-addr "" --log-level error &
  pid=$!
  wait_json "daemon PID $pid" ".pid == $pid" daemon status >/dev/null
}

start_daemon
digest="$(cli image build --path "$source" --name solo --tag latest | jq -er '.digest | select(length > 0)')"
check_image() {
  cli image inspect solo:latest | jq -e --arg digest "$digest" '.digest == $digest' >/dev/null || fail "solo digest changed"
}
check_image
cli agent run solo:latest --name bob --harness stub --interactive false --env STUB_REPLY_INBOX=ack >/dev/null
cli agent start bob >/dev/null
cli agent run solo:latest --name alice --harness stub --interactive false --env 'STUB_SEND=agent:bob|ping' >/dev/null
cli agent exec alice >/dev/null

request="$(wait_json "Alice's ping" '
  .letters | length == 1 and (.[0] | .from == "agent:alice" and .to == "agent:bob"
    and .body == "ping" and .needs_reply)' mail sent --as agent:alice)"
request_id="$(jq -er '.letters[0].id | select(length > 0)' <<<"$request")"
reply="$(wait_json "Bob's ack" '
  .letters | length == 1 and (.[0] | .from == "agent:bob" and .to == "agent:alice"
    and .body == "ack" and (.needs_reply == false))' mail sent --as agent:bob)"
reply_id="$(jq -er --arg id "$request_id" '
  .letters[0] | select(.in_reply_to == $id) | .id | select(length > 0)' <<<"$reply")" || fail "unrelated reply: $reply"
iteration="$(wait_json "Bob's completed iteration" '
  .iterations | length == 1 and .[0].status == "done" and .[0].trigger == "message"' iteration ls bob)"
iteration_id="$(jq -er '.iterations[0].id | select(length > 0)' <<<"$iteration")"
jq -e --arg id "$iteration_id" '.letters[0].produced_in_iteration == $id' <<<"$reply" >/dev/null ||
  fail "reply outside Bob's iteration: $reply"

stop_daemon
start_daemon
check_image
cli mail sent --as agent:alice | jq -e --arg id "$request_id" --arg answer "$reply_id" '
  .letters | length == 1 and .[0].id == $id and .[0].answer_id == $answer
    and (.[0].answered_at | length > 0)' >/dev/null || fail "request missing or open"
cli mail sent --as agent:bob | jq -e --arg id "$reply_id" --arg request "$request_id" '
  .letters | length == 1 and .[0].id == $id and .[0].in_reply_to == $request
    and .[0].body == "ack"' >/dev/null || fail "reply changed or repeated"
cli iteration ls bob | jq -e --arg id "$iteration_id" '
  .iterations | length == 1 and .[0].id == $id and .[0].status == "done"' >/dev/null ||
  fail "iteration changed or repeated"
echo "Standalone core E2E passed"
