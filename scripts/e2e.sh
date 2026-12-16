#!/usr/bin/env bash
# E2E smoke: start a real tariboyd in a temp base dir, drive it with the
# real tariboy CLI, assert on output, shut down cleanly.
set -euo pipefail

BIN="$(cd "$(dirname "$0")/.." && pwd)/bin"
BASE="$(mktemp -d)"
RUNTIME="$(mktemp -d)"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
export TARIBOY_BASE_DIR="$BASE"
export TARIBOY_RUNTIME_DIR="$RUNTIME"
export TARIBOY_ONBOARDING=off
export TARIBOY_NO_AUTOSTART=1
unset TARIBOY_TOOLS_SOCKET TARIBOY_DAEMON_SOCKET
DPID=""
cleanup() {
  if [ -n "$DPID" ]; then
    kill "$DPID" 2>/dev/null || true
    wait "$DPID" 2>/dev/null || true
  fi
  kill "${FAKE_PID:-}" 2>/dev/null || true
  kill "${OTLP_PID:-}" 2>/dev/null || true
  kill "${STORE_PID:-}" 2>/dev/null || true
  rm -rf "${STORE_PULL_BASE:-}" "$BASE" "$RUNTIME"
}
trap cleanup EXIT

export TARIBOY_SHIM_BIN="$BIN/tariboy-shim"
export TARIBOY_STUB_HARNESS="$ROOT/scripts/stub-harness.sh"
chmod +x "$TARIBOY_STUB_HARNESS"
. "$ROOT/scripts/test-image-fixture.sh"
. "$ROOT/scripts/test-tasks-ready.sh"
TEST_IMAGE_SOURCE="$BASE/test-image"
make_test_image_fixture "$TEST_IMAGE_SOURCE"

# Steerable fake-upstream reply text (read per-request by fake-upstream.py). Must
# be exported BEFORE the fake upstream launches so the subprocess inherits it; the
# file itself need not exist yet (absent => the fake serves its default "ok").
export FAKE_UPSTREAM_TEXTFILE="$BASE/fake_text.txt"

echo "--- ai proxy: start the fake upstream"
FAKE_PORT="$( { python3 "$ROOT/scripts/fake-upstream.py" & echo "FAKE_PID=$!" >&3; } 3>"$BASE/fakepid.env" | head -n1 )"
. "$BASE/fakepid.env"
export TARIBOY_UPSTREAM_ANTHROPIC_BASE_URL="http://127.0.0.1:${FAKE_PORT}"
export ANTHROPIC_API_KEY="e2e-dummy-real-key"   # the "real" key the proxy forwards; the fake ignores it

if command -v python3 >/dev/null; then
  echo "--- telemetry: start the fake OTLP collector"
  export TARIBOY_OTLP_HITFILE="$BASE/otlp-hits.txt"
  OTLP_PORT="$( { python3 "$ROOT/scripts/fake-otlp.py" & echo "OTLP_PID=$!" >&3; } 3>"$BASE/otlppid.env" | head -n1 )"
  . "$BASE/otlppid.env"
  export OTEL_EXPORTER_OTLP_ENDPOINT="127.0.0.1:${OTLP_PORT}"
fi

# Disable the embedded web listener for the smoke: it defaults to the fixed
# global port 127.0.0.1:8765, and a bind failure there is now fatal, so an
# isolated smoke must not depend on that port being free. The web UI is covered
# end-to-end by TestWebUIEndToEnd (internal/cli), on its own loopback port.
mkdir "$RUNTIME/home"
HOME="$RUNTIME/home" TARIBOY_SHELL_ENV=1 "$BIN/tariboyd" --base-dir "$BASE" --log-level error --web-addr "" &
DPID=$!

SOCK="$RUNTIME/tariboyd.sock"
for _ in $(seq 1 100); do
  [ -S "$SOCK" ] && break
  sleep 0.05
done
[ -S "$SOCK" ] || { echo "FAIL: socket never appeared"; exit 1; }
wait_for_tasks "$BIN/tariboy" "$SOCK"
wait_for_stores "$BIN/tariboy" "$SOCK"

sa() { "$BIN/tariboy" --socket "$SOCK" "$@"; }

# Agent changes can temporarily block Tasks. Preview exercises iteration.prepare
# without running an iteration or consuming mail.
wait_for_iteration_ready() {
  wait_for_module_read "$BIN/tariboy" "$SOCK" Tasks prompt get "$1" --json
}

# Read the entire stream. With pipefail, grep -q can give the CLI SIGPIPE after a match.
matches() { grep "$@" >/dev/null; }

echo "--- daemon status"
sa daemon status | matches "version " || { echo "FAIL: status"; exit 1; }

echo "--- config set/get"
sa daemon config set log_level debug >/dev/null
sa daemon config get --key log_level | matches "log_level: debug" || { echo "FAIL: config"; exit 1; }

echo "--- json output"
sa daemon status --json | matches '"version"' || { echo "FAIL: --json"; exit 1; }

echo "--- help surfaces"
grep -q '"daemon"' <<<"$(sa --help-json)" || { echo "FAIL: --help-json"; exit 1; }
sa daemon config set --help | matches "Usage:" || { echo "FAIL: --help"; exit 1; }

echo "--- image build (CLI-local, no daemon needed)"
sa image build --name basic-example --tag latest --path "$TEST_IMAGE_SOURCE" | matches "digest:" \
  || { echo "FAIL: image build"; exit 1; }

echo "--- image ls"
sa image ls | matches "basic-example" || { echo "FAIL: image ls"; exit 1; }

echo "--- image prompt (i-am-done tail must be last)"
PROMPT="$(sa image prompt basic-example:latest)"
echo "$PROMPT" | grep -q "i-am-done" || { echo "FAIL: no i-am-done"; exit 1; }
echo "$PROMPT" | tail -n 6 | grep -q "i-am-done" || { echo "FAIL: tail not last"; exit 1; }

echo "--- image rm"
sa image rm basic-example:latest >/dev/null
if sa image ls | matches "basic-example"; then echo "FAIL: image not removed"; exit 1; fi

echo "--- image build for run"
sa image build --name basic-example --tag latest --path "$TEST_IMAGE_SOURCE" | matches "digest:" \
  || { echo "FAIL: image build"; exit 1; }
sa image build --name demo --tag latest --path "$TEST_IMAGE_SOURCE" | matches "digest:" \
  || { echo "FAIL: demo image build"; exit 1; }

echo "--- run agent with the stub harness"
sa agent run basic-example:latest --name smoke --harness stub --interactive false \
  --env "STUB_IMAGE_BUILD=authored:stable|$TEST_IMAGE_SOURCE,STUB_IMAGE_BUILD_OUT=$RUNTIME/agent-build.json" | matches "name: smoke" \
  || { echo "FAIL: agent run"; exit 1; }

echo "--- agent ps shows the agent"
sa agent ps | matches "smoke" || { echo "FAIL: agent ps"; exit 1; }

echo "--- exec one manual iteration"
wait_for_iteration_ready smoke
sa agent exec smoke >/dev/null || { echo "FAIL: agent exec"; exit 1; }

echo "--- wait for the iteration to reach done (stub calls i-am-done)"
DONE=0
for _ in $(seq 1 100); do
  if sa --json iteration ls smoke | matches '"status":"done"'; then DONE=1; break; fi
  sleep 0.1
done
[ "$DONE" = 1 ] || { echo "FAIL: iteration never reached done"; sa --json iteration ls smoke; exit 1; }

echo "--- the agent image-creator tool published its image through Stores"
python3 -I - "$RUNTIME/agent-build.json" <<'PYTHON'
import json, sys
with open(sys.argv[1]) as f:
    result = json.load(f)["result"]
if result["name"] != "authored" or result["tags"] != ["stable"] or not result["digest"]:
    sys.exit("FAIL: unexpected agent image build result")
PYTHON
sa image ls | matches "authored" || { echo "FAIL: missing agent-built image"; exit 1; }

echo "--- iteration ls / inspect"
ITER_ID="$(sa --json iteration ls smoke | grep -o 'smoke-[0-9]*-[0-9]*' | head -n1)"
sa --json iteration inspect smoke "$ITER_ID" | matches '"done":true' \
  || { echo "FAIL: iteration inspect done flag"; exit 1; }

echo "--- mail: create agent B (loop started, no interval: only mail wakes it)"
sa agent run basic-example:latest --name bob --harness stub --interactive false \
  --env "STUB_CALL_DONE=1" | matches "name: bob" \
  || { echo "FAIL: run bob"; exit 1; }
sa agent start bob >/dev/null || { echo "FAIL: start bob"; exit 1; }
bobiters() { sa --json iteration ls bob | { grep -o '"id"' || true; } | wc -l | tr -d ' '; }
BOB_BEFORE="$(bobiters)"

echo "--- mail: agent A mails agent B"
sa agent run basic-example:latest --name alice --harness stub --interactive false \
  --env "STUB_SEND=agent:bob|hello-from-alice,STUB_CALL_DONE=1" | matches "name: alice" \
  || { echo "FAIL: run alice"; exit 1; }
wait_for_iteration_ready alice
sa agent exec alice >/dev/null || { echo "FAIL: exec alice send"; exit 1; }

echo "--- mail: the letter is in alice's sent box and bob's mailbox"
SENT=0
for _ in $(seq 1 100); do
  if sa --json mail sent --as agent:alice | matches "hello-from-alice"; then SENT=1; break; fi
  sleep 0.1
done
[ "$SENT" = 1 ] || { echo "FAIL: mail sent"; sa --json mail sent --as agent:alice; exit 1; }
sa --json mail sent --as agent:alice | matches '"to":"agent:bob"' \
  || { echo "FAIL: sent letter not addressed to bob"; sa --json mail sent --as agent:alice; exit 1; }
sa --json mail inbox --as agent:bob --all | matches '"from":"agent:alice"' \
  || { echo "FAIL: letter missing from bob's mailbox"; sa --json mail inbox --as agent:bob --all; exit 1; }
sa --json mail sent --as agent:alice | matches '"produced_in_iteration":"alice-' \
  || { echo "FAIL: letter not attributed to alice's iteration"; sa --json mail sent --as agent:alice; exit 1; }

echo "--- mail: bob runs a message-triggered iteration"
WOKE=0
for _ in $(seq 1 100); do
  if [ "$(bobiters)" -gt "$BOB_BEFORE" ]; then WOKE=1; break; fi
  sleep 0.1
done
[ "$WOKE" = 1 ] || { echo "FAIL: bob not woken by mail"; sa --json iteration ls bob >&2; sa --json mail inbox --as agent:bob --all >&2; sa --json agent ps >&2; exit 1; }
sa --json iteration ls bob | matches '"trigger":"message"' \
  || { echo "FAIL: bob iteration not message-triggered"; sa --json iteration ls bob; exit 1; }

echo "--- clean up mail agents"
sa agent rm alice --force --purge >/dev/null || { echo "FAIL: rm alice"; exit 1; }
sa agent rm bob --force --purge >/dev/null || { echo "FAIL: rm bob"; exit 1; }

# Opt-in wall-clock schedule check (timing-sensitive; off by default). A one-shot
# ~2s out with no recipient mails the agent itself from system:schedule, and the
# letter triggers an extra iteration.
if [ -n "${E2E_SLOW:-}" ]; then
  echo "--- schedule: agent arms a one-shot that wakes it (E2E_SLOW)"
  sa agent run basic-example:latest --name sched --harness stub --interactive false \
    --capabilities context,status,schedule \
    --env "STUB_SCHEDULE=2,STUB_CALL_DONE=1" | matches "name: sched" \
    || { echo "FAIL: run sched"; exit 1; }
  sa agent start sched >/dev/null || { echo "FAIL: start sched"; exit 1; }
  # First iteration arms the one-shot; the schedule names no recipient, so its
  # letter goes to agent:sched itself.
  wait_for_iteration_ready sched
  sa agent exec sched >/dev/null || { echo "FAIL: exec sched"; exit 1; }
  SCHED_ARMED=0
  for _ in $(seq 1 100); do
    if sa --json iteration ls sched | matches '"status":"done"'; then SCHED_ARMED=1; break; fi
    sleep 0.1
  done
  [ "$SCHED_ARMED" = 1 ] || { echo "FAIL: sched arm iteration"; exit 1; }
  SCHED_BEFORE="$(sa --json iteration ls sched | grep -o '"id"' | wc -l)"
  # Wait up to 5s for the schedule to fire and trigger an extra iteration.
  SCHED_FIRED=0
  for _ in $(seq 1 50); do
    SCHED_NOW="$(sa --json iteration ls sched | grep -o '"id"' | wc -l)"
    if [ "$SCHED_NOW" -gt "$SCHED_BEFORE" ]; then SCHED_FIRED=1; break; fi
    sleep 0.1
  done
  [ "$SCHED_FIRED" = 1 ] || { echo "FAIL: schedule did not wake sched"; sa --json iteration ls sched; exit 1; }
  sa --json iteration ls sched | matches '"trigger":"message"' \
    || { echo "FAIL: schedule iteration not message-triggered"; exit 1; }
  sa --json mail inbox --as agent:sched --all | matches '"from":"system:schedule"' \
    || { echo "FAIL: schedule letter not from system:schedule"; sa --json mail inbox --as agent:sched --all; exit 1; }
  sa agent rm sched --force --purge >/dev/null || { echo "FAIL: rm sched"; exit 1; }
fi

echo "--- ai proxy: an iteration drives agent -> proxy -> fake upstream"
sa agent run basic-example:latest --name usagebot --harness stub --interactive false \
  --env "STUB_AI=1,STUB_CALL_DONE=1" | matches "name: usagebot" \
  || { echo "FAIL: run usagebot"; exit 1; }
wait_for_iteration_ready usagebot
sa agent exec usagebot >/dev/null || { echo "FAIL: exec usagebot"; exit 1; }

echo "--- ai proxy: usage row recorded with attribution + tokens + cost"
RECORDED=0
for _ in $(seq 1 100); do
  if sa --json usage --agent usagebot | matches '"requests":1'; then RECORDED=1; break; fi
  sleep 0.1
done
[ "$RECORDED" = 1 ] || { echo "FAIL: usage not recorded"; sa --json usage --agent usagebot; exit 1; }
sa --json usage --agent usagebot | matches '"input_tokens":100' \
  || { echo "FAIL: token counts wrong"; sa --json usage --agent usagebot; exit 1; }
# cost = 100*5/1e6 (input) + 50*25/1e6 (output) = 0.0005 + 0.00125 = 0.00175
sa --json usage --agent usagebot | matches '"cost_usd":0.00175' \
  || { echo "FAIL: cost wrong (want 100*5/1e6 + 50*25/1e6 = 0.00175)"; sa --json usage --agent usagebot; exit 1; }

echo "--- ai proxy: proxy-transcript.jsonl exists for the iteration"
ITER_DIR="$(ls -d "${TARIBOY_BASE_DIR}/agents/usagebot/iterations/"*/ | head -n1)"
[ -f "${ITER_DIR}proxy-transcript.jsonl" ] || [ -f "${ITER_DIR}proxy-transcript.jsonl.gz" ] \
  || { echo "FAIL: proxy transcript missing in ${ITER_DIR}"; exit 1; }

echo "--- ai proxy: a tight block budget makes the next AI call fail"
sa budget set --scope agent:usagebot --limit-usd 0 --period 24h --mode block >/dev/null \
  || { echo "FAIL: budget set"; exit 1; }
sa agent exec usagebot >/dev/null || { echo "FAIL: exec usagebot 2"; exit 1; }
BLOCKED=0
for _ in $(seq 1 200); do
  if sa --json usage --agent usagebot | matches '"budget_block"' \
     || sa --json budget status | matches '"over":true' 2>/dev/null; then BLOCKED=1; break; fi
  sleep 0.1
done
[ "$BLOCKED" = 1 ] || { echo "FAIL: budget block not observed"; sa budget status; exit 1; }

echo "--- clean up ai proxy agent"
sa agent rm usagebot --force --purge >/dev/null || { echo "FAIL: rm usagebot"; exit 1; }

echo "--- telemetry: an iteration produced an OTLP trace export"
if command -v python3 >/dev/null; then
  TRACED=0
  for _ in $(seq 1 100); do
    if [ -f "$TARIBOY_OTLP_HITFILE" ] && grep -q '/v1/traces' "$TARIBOY_OTLP_HITFILE"; then TRACED=1; break; fi
    sleep 0.1
  done
  [ "$TRACED" = 1 ] || { echo "FAIL: no OTLP trace export captured"; cat "$TARIBOY_OTLP_HITFILE" 2>/dev/null; exit 1; }
fi

echo "--- retention: run an agent through two iterations under keep-1"
sa agent run basic-example:latest --name retbot --harness stub --interactive false | matches "name: retbot" \
  || { echo "FAIL: run retbot"; exit 1; }
wait_for_iteration_ready retbot
sa agent exec retbot >/dev/null || { echo "FAIL: exec retbot 1"; exit 1; }
for _ in $(seq 1 100); do sa --json iteration ls retbot | matches '"status":"done"' && break; sleep 0.1; done
sa agent exec retbot >/dev/null || { echo "FAIL: exec retbot 2"; exit 1; }
TWO=0
for _ in $(seq 1 100); do
  if [ "$(sa --json iteration ls retbot | grep -o '"id"' | wc -l)" -ge 2 ]; then TWO=1; break; fi
  sleep 0.1
done
[ "$TWO" = 1 ] || { echo "FAIL: retbot never had 2 iterations"; exit 1; }
OLD_ITER="$(sa --json iteration ls retbot | grep -o 'retbot-[0-9]*-[0-9]*' | head -n1)"

echo "--- retention: set keep 1 and prune"
sa retention set retbot --keep-iterations 1 >/dev/null || { echo "FAIL: retention set"; exit 1; }
sa --json retention get retbot | matches '"keep_iterations":1' || { echo "FAIL: retention get"; exit 1; }
sa --json prune retbot | matches "\"pruned\"" || { echo "FAIL: prune"; exit 1; }
REMAIN="$(sa --json iteration ls retbot | grep -o '"id"' | wc -l | tr -d ' ')"
[ "$REMAIN" = 1 ] || { echo "FAIL: prune did not reduce to 1 iteration (got $REMAIN)"; exit 1; }
[ -f "${TARIBOY_BASE_DIR}/agents/retbot/archive/${OLD_ITER}.tar.gz" ] \
  || { echo "FAIL: pruned iteration not archived"; ls "${TARIBOY_BASE_DIR}/agents/retbot/archive/" 2>/dev/null; exit 1; }
if [ -d "${TARIBOY_BASE_DIR}/agents/retbot/iterations/${OLD_ITER}" ]; then echo "FAIL: pruned iteration dir still present"; exit 1; fi

echo "--- backup: set a secret then back up (values must NOT travel)"
sa secret set retbot API_KEY e2e-sentinel-secret >/dev/null || { echo "FAIL: secret set"; exit 1; }
BK="$BASE/retbot.tar.gz"
sa backup retbot -o "$BK" | matches "sha256:" || { echo "FAIL: backup"; exit 1; }
[ -f "$BK" ] || { echo "FAIL: backup file missing"; exit 1; }
if zcat "$BK" 2>/dev/null | grep -a -q "e2e-sentinel-secret"; then echo "FAIL: secret value leaked into backup"; exit 1; fi

echo "--- restore: recreate under a new name"
sa restore "$BK" --name retclone >/dev/null || { echo "FAIL: restore"; exit 1; }
sa agent ps | matches "retclone" || { echo "FAIL: restored agent missing"; sa agent ps; exit 1; }

echo "--- clean up retention/backup agents"
sa agent rm retbot --force --purge >/dev/null || { echo "FAIL: rm retbot"; exit 1; }
sa agent rm retclone --force --purge >/dev/null || { echo "FAIL: rm retclone"; exit 1; }

echo "--- compose: groups end to end"
# A real image the compose agents run.
sa image build --name analyst --tag latest --path "$TEST_IMAGE_SOURCE" | matches "digest:" \
  || { echo "FAIL: compose image build"; exit 1; }

# The two members run the stub harness so message-triggered iterations complete
# with no real API key (a received letter is observable as an iteration; see below). The
# non-lead (writer) also drives one AI call per iteration (STUB_AI) so the
# per-group budget can be enforced end to end against the fake upstream.
mkdir -p "$BASE/test-bin"
ln -s "$TARIBOY_STUB_HARNESS" "$BASE/test-bin/claude"
COMPOSE="$BASE/tariboy-compose.yaml"
cat > "$COMPOSE" <<YAML
version: 1
groups:
  research-team:
    lead: scout
    budget: { limit_usd: 50, period: 24h, mode: enforce }
agents:
  scout:
    image: analyst:latest
    group: research-team
    harness: { type: claude }
    env: { PATH: "$BASE/test-bin:$PATH", STUB_CALL_DONE: "1" }
  writer:
    image: analyst:latest
    group: research-team
    harness: { type: claude }
    env: { PATH: "$BASE/test-bin:$PATH", STUB_CALL_DONE: "1", STUB_AI: "1" }
YAML

# up: reconcile desired -> actual.
"$BIN/tariboy" --socket "$SOCK" compose -f "$COMPOSE" up \
  || { echo "FAIL: compose up"; exit 1; }

# Group exists with the right lead and both members.
sa --json group inspect research-team | matches '"lead":"scout"' \
  || { echo "FAIL: group lead"; exit 1; }
sa --json group inspect research-team | matches '"scout"' \
  || { echo "FAIL: group member scout"; exit 1; }
sa --json group inspect research-team | matches '"writer"' \
  || { echo "FAIL: group member writer"; exit 1; }

# The group's mail address is group:<name>.
sa group inspect research-team | matches 'broadcast: group:research-team' \
  || { echo "FAIL: group broadcast address"; sa group inspect research-team; exit 1; }

# The group budget is applied (compose group budget -> group:<name> scope).
sa --json budget ls | matches 'group:research-team' \
  || { echo "FAIL: group budget not applied"; exit 1; }

# status shows no drift after up (checked before we mutate any budget below).
"$BIN/tariboy" --socket "$SOCK" compose -f "$COMPOSE" status | matches "drift: 0" \
  || { echo "FAIL: compose status drift"; exit 1; }

# --- Group mail fan-out.
# Both members are loop-enabled and event-only (no interval), so an iteration
# can ONLY appear from a letter: iteration counts are a faithful proxy for "did
# this member receive the letter". (`|| true` masks grep's no-match exit under
# pipefail so an empty count reads as 0 instead of aborting the script.)
witers() { sa --json iteration ls writer | { grep -o '"id"' || true; } | wc -l | tr -d ' '; }
sciters() { sa --json iteration ls scout | { grep -o '"id"' || true; } | wc -l | tr -d ' '; }

# Baseline: nobody has run.
[ "$(witers)" = 0 ] || { echo "FAIL: writer ran before any letter"; sa --json iteration ls writer; exit 1; }
[ "$(sciters)" = 0 ] || { echo "FAIL: scout ran before any letter"; sa --json iteration ls scout; exit 1; }

# The customer mails group:research-team: it expands to every member.
sa mail send --to group:research-team --subject "hello team" --text "hello team" --notice >/dev/null \
  || { echo "FAIL: send to group"; exit 1; }
sa --json mail sent | matches '"to":"agent:scout"' \
  || { echo "FAIL: group letter not expanded to scout"; sa --json mail sent; exit 1; }
sa --json mail sent | matches '"to":"agent:writer"' \
  || { echo "FAIL: group letter not expanded to writer"; sa --json mail sent; exit 1; }
# Both members wake with a message-triggered iteration.
W_WOKE=0
for _ in $(seq 1 100); do
  if sa --json iteration ls writer | matches '"trigger":"message"'; then W_WOKE=1; break; fi
  sleep 0.1
done
[ "$W_WOKE" = 1 ] || { echo "FAIL: group letter did not reach writer"; sa --json iteration ls writer; exit 1; }
SC_WOKE=0
for _ in $(seq 1 100); do
  if sa --json iteration ls scout | matches '"trigger":"message"'; then SC_WOKE=1; break; fi
  sleep 0.1
done
[ "$SC_WOKE" = 1 ] || { echo "FAIL: group letter did not reach scout"; sa --json iteration ls scout; exit 1; }

# --- Discriminant per-group budget enforcement (red/green) via the fake upstream.
# GREEN: under the group's 50 USD budget, a member's AI call reaches the upstream
# (usage request count strictly increases) and is NOT blocked.
wreq() {
  local r
  r="$(sa --json usage --agent writer 2>/dev/null | python3 -c '
import json
import sys

try:
    print(int(json.load(sys.stdin).get("total_requests", 0)))
except (json.JSONDecodeError, TypeError, ValueError):
    print(0)
')" || r=0
  echo "${r:-0}"
}
WREQ_BEFORE="$(wreq)"
sa agent exec writer >/dev/null || { echo "FAIL: exec writer (under budget)"; exit 1; }
PASSED=0
for _ in $(seq 1 100); do
  if [ "$(wreq)" -gt "$WREQ_BEFORE" ]; then PASSED=1; break; fi
  sleep 0.1
done
[ "$PASSED" = 1 ] || { echo "FAIL: under-budget member AI call did not reach the upstream"; sa --json usage --agent writer; exit 1; }
if sa --json logs writer | matches 'budget_block'; then
  echo "FAIL: member was blocked while under the group budget"; sa --json logs writer; exit 1
fi

# The enforced group budget is now visible in `budget status` too: with spend
# incurred, the group:research-team scope appears (member-aggregate spend), so an
# operator can see the group's spend-vs-limit that member requests are checked
# against -- not just `budget ls`.
sa --json budget status | matches 'group:research-team' \
  || { echo "FAIL: group budget scope not shown in budget status"; sa --json budget status; exit 1; }

# RED: tighten the GROUP budget to 0 (block). Enforcement aggregates member
# spend across the group and rejects the member's request at the proxy, recording
# a budget_block audit event -- the faithful signal for the *enforced* block,
# which lags the live `budget status` view by the ~15s budget-cache refresh. Drive
# the member's AI call until that refresh picks up the new limit.
sa budget set --scope group:research-team --limit-usd 0 --period 24h --mode block >/dev/null \
  || { echo "FAIL: set tight group budget"; exit 1; }
BLOCKED=0
for _ in $(seq 1 25); do
  sa agent exec writer >/dev/null 2>&1 || true
  sleep 0.8
  if sa --json logs writer | matches 'budget_block'; then BLOCKED=1; break; fi
done
[ "$BLOCKED" = 1 ] || { echo "FAIL: over-budget member request was NOT blocked"; sa --json logs writer; exit 1; }
# The block was attributed to the GROUP scope (not an agent/global budget).
sa --json logs writer | grep 'budget_block' | matches 'group:research-team' \
  || { echo "FAIL: block not attributed to the group scope"; sa --json logs writer; exit 1; }

# down --volumes removes agents, the group, and the shared dir.
"$BIN/tariboy" --socket "$SOCK" compose -f "$COMPOSE" down --volumes \
  || { echo "FAIL: compose down"; exit 1; }
sa --json group ls | matches '"count":0' \
  || { echo "FAIL: group not removed by down"; sa --json group ls; exit 1; }
[ ! -d "$BASE/groups/research-team" ] \
  || { echo "FAIL: shared dir survived down --volumes"; exit 1; }
if sa --json agent ps | matches '"scout"'; then echo "FAIL: agent scout survived down"; sa --json agent ps; exit 1; fi
if sa --json agent ps | matches '"writer"'; then echo "FAIL: agent writer survived down"; sa --json agent ps; exit 1; fi

echo "--- compose: groups OK"

echo "--- stop and remove the agent"
sa agent stop smoke >/dev/null || { echo "FAIL: agent stop"; exit 1; }
sa agent rm smoke --force --purge >/dev/null || { echo "FAIL: agent rm"; exit 1; }
if sa --json agent ps | matches '"name":"smoke"'; then echo "FAIL: agent not removed"; sa --json agent ps >&2; exit 1; fi

echo "--- graceful shutdown"
kill -TERM "$DPID"
wait "$DPID" || { echo "FAIL: daemon exited non-zero"; exit 1; }
DPID=""

echo "--- tariboy-store: TLS push/pull round-trip"
echo "--- store: use the previously built demo:latest for the round-trip"

STORE_DIR="$BASE/store-data"
STORE_CERT="$BASE/store-cert"
STORE_PULL_BASE="$(mktemp -d)"
mkdir -p "$STORE_DIR" "$STORE_CERT"
# Self-signed cert (SAN 127.0.0.1) via the stdlib helper (no openssl dependency).
( cd "$ROOT" && export PATH="$HOME/.local/go-toolchain/bin:$PATH" && go run ./scripts/gen-cert "$STORE_CERT" )
# Bootstrap readwrite token.
STORE_TOKEN="store-e2e-token"
printf '%s' "$STORE_TOKEN" > "$BASE/store-token"

"$BIN/tariboy-store" \
  --addr 127.0.0.1:8444 \
  --data-dir "$STORE_DIR" \
  --tls-cert "$STORE_CERT/cert.pem" \
  --tls-key "$STORE_CERT/key.pem" \
  --token-file "$BASE/store-token" &
STORE_PID=$!

# Wait until the store answers TLS (bounded).
STORE_UP=0
for _ in $(seq 1 100); do
  if curl -s --cacert "$STORE_CERT/cert.pem" "https://127.0.0.1:8444/v1/images" >/dev/null 2>&1; then STORE_UP=1; break; fi
  sleep 0.1
done
[ "$STORE_UP" = 1 ] || { echo "FAIL: tariboy-store never came up"; kill "$STORE_PID" 2>/dev/null; exit 1; }

# The image built earlier in the e2e (demo:latest) lives under $TARIBOY_BASE_DIR/images.
sa() { "$BIN/tariboy" "$@"; }

echo "--- store: login (token via stdin, never argv)"
printf '%s' "$STORE_TOKEN" | sa login https://127.0.0.1:8444 --ca "$STORE_CERT/cert.pem" \
  | matches "logged_in: true" || { echo "FAIL: store login"; kill "$STORE_PID" 2>/dev/null; exit 1; }

echo "--- store: push demo:latest"
sa push demo:latest --registry https://127.0.0.1:8444 | matches -E "pushed: true|skipped: true" \
  || { echo "FAIL: store push"; kill "$STORE_PID" 2>/dev/null; exit 1; }

echo "--- store: pull into a fresh base dir and verify digest"
# A tag is a pointer file naming the ref id its content is stored under.
SRC_DIGEST="$(cat "$TARIBOY_BASE_DIR/images/demo/tags/latest" | tr -d '[:space:]')"
# The login credentials live under the original base dir; the pull base dir has no
# registries.json, so copy the credentials across for the fresh-dir pull to auth.
mkdir -p "$STORE_PULL_BASE"
cp "$TARIBOY_BASE_DIR/registries.json" "$STORE_PULL_BASE/registries.json"
TARIBOY_BASE_DIR="$STORE_PULL_BASE" sa pull demo:latest --registry https://127.0.0.1:8444 \
  | matches "pulled: true" || { echo "FAIL: store pull"; kill "$STORE_PID" 2>/dev/null; exit 1; }

PULLED_DIGEST="$(cat "$STORE_PULL_BASE/images/demo/tags/latest" | tr -d '[:space:]')"
[ "$PULLED_DIGEST" = "$SRC_DIGEST" ] || { echo "FAIL: pulled digest $PULLED_DIGEST != source $SRC_DIGEST"; kill "$STORE_PID" 2>/dev/null; exit 1; }
echo "--- store: digest matches end to end ($SRC_DIGEST)"
kill "$STORE_PID" 2>/dev/null || true
rm -rf "$STORE_PULL_BASE"

echo "E2E OK"
