#!/usr/bin/env bash
# Isolated operator/agent contract for the dual-mode Native Tasks client.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
source "$ROOT/scripts/test-tasks-ready.sh"
BASE="$(mktemp -d)"
RUNTIME="$(mktemp -d)"
BIN="$RUNTIME/bundle"
export TARIBOY_BASE_DIR="$BASE"
export TARIBOY_RUNTIME_DIR="$RUNTIME"
export TARIBOY_ONBOARDING=off
export TARIBOY_NO_AUTOSTART=1
export TARIBOY_SHIM_BIN="$BIN/tariboy-shim"
export TARIBOY_STUB_HARNESS="$ROOT/scripts/stub-harness.sh"
unset TARIBOY_TOOLS_SOCKET TARIBOY_DAEMON_SOCKET

SOCK="$RUNTIME/tariboyd.sock"
DPID=""
trap '"$BIN/tariboy" --socket "$SOCK" agent kill worker >/dev/null 2>&1 || true; kill "${DPID:-}" 2>/dev/null || true; wait "${DPID:-}" 2>/dev/null || true; rm -rf "$BASE" "$RUNTIME"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

# Compile the current source without modifying workspace artifacts. The
# bundled modules sit beside the daemon, as in an installation.
cd "$ROOT"
for name in tariboyd tariboy tariboy-tasks tariboy-module-tasks tariboy-mail tariboy-scripts tariboy-module-scripts tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-shim tariboy-module-telegram; do
  go build -trimpath -o "$BIN/$name" "./cmd/$name"
done

[ -x "$BIN/tariboy-tasks" ] || fail "missing $BIN/tariboy-tasks"
ttasks() { "$BIN/tariboy-tasks" "$@"; }
[ -x "$BIN/tariboy-mail" ] || fail "missing $BIN/tariboy-mail"
tmail() { "$BIN/tariboy-mail" "$@"; }
mkdir "$RUNTIME/prerequisites" "$RUNTIME/home"
ln -s "$(command -v python3)" "$RUNTIME/prerequisites/python3"

# A previous installation can leave a stale client on the account PATH.
LOCAL_BIN="$RUNTIME/home/.local/bin"
mkdir -p "$LOCAL_BIN"
ln -s "$BIN/tariboy-tasks" "$LOCAL_BIN/ttasks"
AGENT_BIN="$RUNTIME/agent-programs/worker"
HOME="$RUNTIME/home" TARIBOY_SHELL_ENV=1 PATH="$LOCAL_BIN:$RUNTIME/prerequisites:/usr/bin:/bin" "$BIN/tariboyd" --base-dir "$BASE" --http-addr "" --log-level error &
DPID=$!
wait_for_tasks "$BIN/tariboy" "$SOCK"
wait_for_stores "$BIN/tariboy" "$SOCK"
TASKS_CLIENT="$BASE/modules/tasks/$(ttasks --version)/tariboy-tasks"
check_shared_bins() {
  for dir in "$RUNTIME/bin" "$RUNTIME/core-bin"; do
    for name in ttasks tscripts; do
      test ! -e "$dir/$name" && test ! -L "$dir/$name" || fail "shared command $dir/$name"
    done
  done
  test "$(readlink "$LOCAL_BIN/ttasks")" = "$BIN/tariboy-tasks" || fail "account link changed"
  test ! -e "$LOCAL_BIN/tscripts" && test ! -L "$LOCAL_BIN/tscripts" || fail "created account tscripts"
}
check_shared_bins

IMAGE_SOURCE="$RUNTIME/tasks-image"
mkdir -p "$IMAGE_SOURCE/skills/tasks/scripts" "$IMAGE_SOURCE/skills/scripts/scripts"
cat >"$IMAGE_SOURCE/Tariboyfile.yaml" <<'YAML'
schema_version: 2
capabilities:
  - name: tasks
  - name: scripts
skills:
  - dir: ./skills/tasks
  - dir: ./skills/scripts
prompts: []
YAML
cat >"$IMAGE_SOURCE/skills/scripts/SKILL.md" <<'MARKDOWN'
---
name: scripts
description: Exercise the tscripts launcher.
---
MARKDOWN
cat >"$IMAGE_SOURCE/skills/scripts/scripts/scripts.sh" <<'SH'
#!/bin/sh
exec tscripts "$@"
SH
chmod 0700 "$IMAGE_SOURCE/skills/scripts/scripts/scripts.sh"
cat >"$IMAGE_SOURCE/skills/tasks/SKILL.md" <<'MARKDOWN'
---
name: tasks
description: Exercise the identity-bound Tasks launcher.
---
MARKDOWN
cat >"$IMAGE_SOURCE/skills/tasks/scripts/tasks.sh" <<'SH'
#!/bin/sh
exec ttasks "$@"
SH
chmod 0700 "$IMAGE_SOURCE/skills/tasks/scripts/tasks.sh"
"$BIN/tariboy" --socket "$SOCK" image build --name tasks-test --tag latest --path "$IMAGE_SOURCE" >/dev/null

echo "--- operator mode sees and updates both queues"
ttasks queue create --prefix OPS --name "Operator Queue" >/dev/null
ttasks queue create --prefix AGT --name "Agent Queue" >/dev/null
ttasks queue get OPS --json | grep -q '"prefix":"OPS"' || fail "operator queue argument was lost"
ttasks queue trigger create OPS --pattern 'user:*' --action create_task >/dev/null
ttasks queue trigger list OPS --json | grep -q '"pattern":"user:\*"' || fail "queue trigger was not created"
if ttasks queue trigger create OPS --pattern external:incidents --action create_task >/dev/null 2>&1; then
  fail "queue trigger accepted a channel pattern"
fi

echo "--- a letter to queue:OPS from the customer creates a task through the trigger"
tmail send --to queue:OPS --subject "incident on api" --text "the api returns 500" >/dev/null \
  || fail "operator could not mail queue:OPS"
INGRESS=""
for _ in $(seq 1 100); do
  INGRESS="$(ttasks list --queue OPS --json)"
  printf '%s' "$INGRESS" | grep -q '"title":"incident on api"' && break
  sleep 0.1
done
printf '%s' "$INGRESS" | grep -q '"title":"incident on api"' || { printf '%s\n' "$INGRESS" >&2; fail "trigger did not create the task from the letter"; }
tmail sent --json | grep -q '"to":"queue:OPS"' || fail "the queue letter is missing from the customer sent box"
if ttasks workflows versions cli-flow >/dev/null 2>&1; then
  fail "removed workflows command still runs"
fi
# Task keys are random, so every later reference reads the key the daemon minted.
task_key() { grep -o '"key":"[^"]*"' | head -1 | cut -d'"' -f4; }
OPS_KEY="$(ttasks create --queue OPS --title "operator task" --json | task_key)"
AGT_KEY="$(ttasks create --queue AGT --title "agent task" --json | task_key)"
[ -n "$OPS_KEY" ] && [ -n "$AGT_KEY" ] || fail "task creation did not report a key"
OPERATOR="$(ttasks mine --json)"
printf '%s' "$OPERATOR" | grep -q '"queue":"OPS"' || fail "operator did not see OPS"
printf '%s' "$OPERATOR" | grep -q '"queue":"AGT"' || fail "operator did not see AGT"
ttasks update "$OPS_KEY" --title "operator updated" >/dev/null
ttasks update "$AGT_KEY" --title "agent updated" >/dev/null
ttasks show "$OPS_KEY" --json | grep -q '"title":"operator updated"' || fail "operator did not update OPS"
ttasks show "$AGT_KEY" --json | grep -q '"title":"agent updated"' || fail "operator did not update AGT"
CHILD_KEY="$(ttasks create --parent "$OPS_KEY" --title "operator child" --json | task_key)"
SUBTREE="$(ttasks list --subtree "$OPS_KEY" --json)"
printf '%s' "$SUBTREE" | grep -q "\"key\":\"$CHILD_KEY\"" || fail "list --subtree missed the child"
if printf '%s' "$SUBTREE" | grep -q "\"key\":\"$OPS_KEY\""; then
  fail "list --subtree included its root"
fi
ttasks list --text "OPERATOR UPDATED" --sort updated | grep -q "$OPS_KEY" || fail "list --text table missed the task"
ttasks list --limit 1 | grep -q '^next: ttasks list --limit 1 --after ' || fail "list did not print the next page command"

echo "--- agent mode is identity-bound to its real tools socket"
"$BIN/tariboy" --socket "$SOCK" agent run tasks-test:latest --name worker --harness stub --interactive false \
  --env "STUB_SLEEP=300,STUB_CALL_DONE=0,STUB_TASKS_MINE=$RUNTIME/agent-tasks.json" >/dev/null
ttasks assign "$AGT_KEY" worker >/dev/null
"$BIN/tariboy" --socket "$SOCK" agent exec worker >/dev/null
for _ in $(seq 1 200); do
  [ -S "$RUNTIME/worker.sock" ] && break
  sleep 0.05
done
[ -S "$RUNTIME/worker.sock" ] || fail "agent tools socket did not start"
for _ in $(seq 1 200); do
  [ -s "$RUNTIME/agent-tasks.json" ] && break
  sleep 0.05
done
[ -s "$RUNTIME/agent-tasks.json" ] || fail "daemon-launched agent could not invoke bundled ttasks"
grep -q '"queue":"AGT"' "$RUNTIME/agent-tasks.json" || fail "launched agent did not see assigned task"
test "$(cat "$RUNTIME/agent-tasks.json.path")" = "$AGENT_BIN/ttasks" || fail "agent resolved an inherited ttasks"
test ! -e "$BASE/agents/worker/bin/ttasks" && test ! -L "$BASE/agents/worker/bin/ttasks" || fail "ttasks was created in the image bin"
test "$(readlink "$AGENT_BIN/ttasks")" = "$TASKS_CLIENT" || fail "agent alias does not select the Tasks module's client"
check_shared_bins
agent_tasks() { "$AGENT_BIN/ttasks" "$@"; }
AGENT="$(TARIBOY_TOOLS_SOCKET="$RUNTIME/worker.sock" agent_tasks mine --json)"
printf '%s' "$AGENT" | grep -q '"queue":"AGT"' || fail "agent did not see assigned AGT task"
if printf '%s' "$AGENT" | grep -q '"queue":"OPS"'; then
  fail "agent saw operator-only OPS task"
fi
TARIBOY_TOOLS_SOCKET="$RUNTIME/worker.sock" agent_tasks list --queue AGT --sort priority | grep -q "$AGT_KEY" || fail "agent list missed its AGT task"
[ "$(TARIBOY_TOOLS_SOCKET="$RUNTIME/worker.sock" agent_tasks list --subtree "$OPS_KEY")" = "no tasks match" ] || fail "agent list --subtree exposed an invisible tree"

echo "--- the agent can read assessments without write permission"
assessment() { TARIBOY_TOOLS_SOCKET="$RUNTIME/worker.sock" "$BIN/tariboy" assessment "$@"; }
assessment ls --json >/dev/null
if assessment add --file - <<<'{}' 2>"$RUNTIME/assessment.stderr"; then
  fail "agent wrote an assessment without permission"
fi
grep -q 'not enabled for this agent' "$RUNTIME/assessment.stderr" || fail "expected assessment permission denial"

echo "--- tscripts runs, schedules, reruns and removes agent scripts"
# The scripts module links tscripts to its own copy of tariboy-scripts once
# it serves.
for _ in $(seq 1 200); do
  case "$(readlink "$AGENT_BIN/tscripts" 2>/dev/null || true)" in
    "$BASE/modules/scripts/"*/tariboy-scripts) break ;;
  esac
  sleep 0.1
done
case "$(readlink "$AGENT_BIN/tscripts" 2>/dev/null || true)" in
  "$BASE/modules/scripts/"*/tariboy-scripts) ;;
  *) fail "tscripts is not the scripts module's program: $(readlink "$AGENT_BIN/tscripts" 2>/dev/null || echo missing)" ;;
esac
tscripts() { TARIBOY_TOOLS_SOCKET="$RUNTIME/worker.sock" "$AGENT_BIN/tscripts" "$@"; }
# jget EXPR prints a Python expression over the JSON document d on stdin.
jget() { python3 -c 'import json, sys; d = json.load(sys.stdin); print(eval(sys.argv[1]))' "$1"; }
# wait_runs ID EXPR waits up to 20 s until EXPR holds for the runs of script ID.
wait_runs() {
  for _ in $(seq 1 200); do
    [ "$(tscripts runs "$1" --json | jget "$2")" = True ] && return 0
    sleep 0.1
  done
  tscripts runs "$1" >&2 || true
  fail "runs of $1 never matched: $2"
}
ONCE="$(tscripts run e2e-once --description "e2e once" -- echo hello-from-tscripts --json)"
ONCE_ID="$(printf '%s' "$ONCE" | jget 'd["script"]["id"]')"
ONCE_RUN="$(printf '%s' "$ONCE" | jget 'd["run"]["id"]')"
wait_runs "$ONCE_ID" "any(r['id'] == '$ONCE_RUN' and r['status'] == 'succeeded' for r in d['runs'])"
LOGS="$(tscripts logs "$ONCE_RUN")"
printf '%s\n' "$LOGS" | grep -q 'hello-from-tscripts' || { printf '%s\n' "$LOGS" >&2; fail "tscripts logs missed the run output"; }
EVERY_ID="$(tscripts schedule e2e-quiet --every 1 -- 'exit 111' --json | jget 'd["script"]["id"]')"
wait_runs "$EVERY_ID" "any(r.get('exit_code') == 111 for r in d['runs'])"
[ "$(tscripts ls --json | jget "[s['state'] for s in d['scripts'] if s['id'] == '$EVERY_ID']")" = "['active']" ] \
  || fail "a quiet exit 111 stopped the schedule"
RERUN="$(tscripts rerun "$ONCE_ID" --json | jget 'd["id"]')"
[ "$RERUN" != "$ONCE_RUN" ] || fail "tscripts rerun did not start a new run"
wait_runs "$ONCE_ID" "any(r['id'] == '$RERUN' and r['status'] == 'succeeded' for r in d['runs'])"
tscripts cancel "$EVERY_ID" | grep -q '^cancelled: true$' || fail "tscripts cancel did not cancel the schedule"
tscripts rm "$ONCE_ID" | grep -q '^removed: true$' || fail "tscripts rm did not remove the one-shot script"
tscripts rm "$EVERY_ID" | grep -q '^removed: true$' || fail "tscripts rm did not remove the schedule"
[ "$(tscripts ls --json | jget "[s['id'] for s in d['scripts'] if s['id'] in ('$ONCE_ID', '$EVERY_ID')]")" = "[]" ] \
  || fail "tscripts ls still shows removed scripts"
set +e
tscripts schedule e2e-refused --every 5 --quiet-exit 3 -- true >"$RUNTIME/quiet.stdout" 2>"$RUNTIME/quiet.stderr"
CODE=$?
set -e
[ "$CODE" -eq 2 ] && grep -q -- '--quiet-exit is not supported' "$RUNTIME/quiet.stderr" || fail "schedule --quiet-exit exit=$CODE, want 2 and a refusal"

echo "--- unreachable agent socket never falls back to operator mode"
set +e
TARIBOY_TOOLS_SOCKET="$RUNTIME/missing.sock" agent_tasks mine --json >"$RUNTIME/missing.stdout" 2>"$RUNTIME/missing.stderr"
CODE=$?
set -e
[ "$CODE" -eq 2 ] || fail "missing agent socket exit=$CODE, want 2"
[ ! -s "$RUNTIME/missing.stdout" ] || fail "missing agent socket returned operator data"
unset TARIBOY_TOOLS_SOCKET
ttasks mine --json | grep -q '"queue":"OPS"' || fail "operator daemon was not still available"

# A broken or rejecting tools socket must not cause even a failed operator request.
python3 -I - "$AGENT_BIN" "$BIN" "$RUNTIME" <<'PY'
import os, socketserver, subprocess, sys, threading
from http.server import BaseHTTPRequestHandler

agent, bundle, runtime = sys.argv[1:]
class Reject(BaseHTTPRequestHandler):
    def do_GET(self):
        self.server.requests.append(self.path)
        self.send_response_only(403)
        self.end_headers()
    do_POST = do_GET

os.mkdir(runtime + "/probe")
with socketserver.UnixStreamServer(runtime + "/probe/tariboyd.sock", Reject) as operator, \
     socketserver.UnixStreamServer(runtime + "/deny.sock", Reject) as denied:
    for server in operator, denied:
        server.requests = []
        threading.Thread(target=server.serve_forever, daemon=True).start()
    for socket in [runtime + "/missing.sock", denied.server_address]:
        env = dict(os.environ, TARIBOY_RUNTIME_DIR=runtime + "/probe", TARIBOY_TOOLS_SOCKET=socket)
        for command in [[agent + "/ttasks", "mine"], [agent + "/tscripts", "ls"],
                        [runtime + "/core-bin/tmail", "inbox"], [bundle + "/tariboy", "assessment", "ls"]]:
            denied.requests.clear()
            result = subprocess.run(command, env=env, capture_output=True, timeout=5)
            if result.returncode == 0 or operator.requests or (socket == denied.server_address and not denied.requests):
                sys.exit(f"FAIL: {command}: {result}, operator={operator.requests}, agent={denied.requests}")
    for domain, verb in [("tasks", "mine"), ("mail", "inbox")]:
        operator.requests.clear()
        denied.requests.clear()
        subprocess.run([bundle + "/tariboy", domain, verb], env=env, capture_output=True, timeout=5)
        if not operator.requests or denied.requests:
            sys.exit(f"FAIL: explicit operator {domain} used the wrong socket")
PY

echo "--- the daemon serves the committed OpenAPI snapshot and matches its schemas"
# -v and the PASS line prove the test ran: without its variables it skips.
OPENAPI_E2E_SOCKET="$SOCK" OPENAPI_E2E_AGENT=worker OPENAPI_E2E_QUEUE=OPS OPENAPI_E2E_TASK="$OPS_KEY" \
  go test ./internal/core/commands -run '^TestDaemonOpenAPIContract$' -count=1 -v >"$RUNTIME/openapi.out" 2>&1 \
  || { cat "$RUNTIME/openapi.out" >&2; fail "daemon OpenAPI contract"; }
grep -q -- '--- PASS: TestDaemonOpenAPIContract' "$RUNTIME/openapi.out" || { cat "$RUNTIME/openapi.out" >&2; fail "daemon OpenAPI contract did not run"; }

echo "--- disabled modules withdraw agent programs and refuse stale clients"
for name in scripts tasks; do
  "$BIN/tariboy" --socket "$SOCK" module disable "$name" >/dev/null
  test ! -e "$AGENT_BIN/t$name" && test ! -L "$AGENT_BIN/t$name" || fail "disabled t$name retained"
done
check_shared_bins
if TARIBOY_TOOLS_SOCKET="$RUNTIME/worker.sock" "$LOCAL_BIN/ttasks" mine --json >"$RUNTIME/stale.stdout" 2>"$RUNTIME/stale.stderr"; then
  fail "stale client accessed disabled Tasks"
fi
grep -q 'module_unavailable' "$RUNTIME/stale.stderr" || fail "expected disabled Tasks refusal"
[ ! -s "$RUNTIME/stale.stdout" ] || fail "disabled Tasks returned data"

echo "PASS: isolated operator and identity-bound agent Tasks modes"
