#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
script="$ROOT/scripts/tariboy-smoke.sh"
makefile="$ROOT/Makefile"
env_helper="$ROOT/scripts/smoke-codex-env.sh"

grep -q 'TARIBOY_SMOKE_REAL_HARNESS=codex TARIBOY_SMOKE_REQUIRE_REAL=1' "$makefile"
grep -q 'TARIBOY_SMOKE_REAL_HARNESS.*:-codex' "$script"
grep -q 'run_codex_case.*-codex-interactive.*true' "$script"
grep -q 'smoke_codex_env_setup.*CODEX_BIN' "$script"
grep -q 'trust_level = "trusted"' "$script"
! grep -q -- '--harness claude' "$script"
! grep -q 'command -v claude' "$script"

tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
mkdir -p "$tmp/source" "$tmp/bin" "$tmp/temps"
cat >"$tmp/bin/custom-codex" <<'SH'
#!/bin/sh
printf 'custom-codex-runtime\n'
SH
chmod +x "$tmp/bin/custom-codex"
output="$(TMPDIR="$tmp/temps" bash -c '
  set -euo pipefail
  source "$1"
  smoke_codex_env_setup "$2" "$3"
  test "$(readlink "$SMOKE_CODEX_BIN_DIR/codex")" = "$3"
  codex
' _ "$env_helper" "$tmp/source" "$tmp/bin/custom-codex")"
[ "$output" = "custom-codex-runtime" ]

# A failure while copying credentials happens after mktemp but before the main
# smoke cleanup is installed. The helper's immediate trap must still reap it.
printf '{}\n' >"$tmp/source/auth.json"
if TMPDIR="$tmp/temps" bash -c '
  set -euo pipefail
  cp() { return 42; }
  source "$1"
  smoke_codex_env_setup "$2" "$3"
' _ "$env_helper" "$tmp/source" "$tmp/bin/custom-codex"; then
  echo "FAIL: forced credential-copy failure unexpectedly succeeded" >&2
  exit 1
fi
[ -z "$(find "$tmp/temps" -mindepth 1 -print -quit)" ]

source "$ROOT/scripts/test-image-fixture.sh"
make_test_image_fixture "$tmp/image"
python3 - "$tmp" <<'PY'
import json
import os
import socketserver
import subprocess
import sys
import threading
from http.server import BaseHTTPRequestHandler

os.chdir(sys.argv[1])
loop = "image/skills/loop/scripts/loop.sh"
requests = []

class Tools(BaseHTTPRequestHandler):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        requests.append((self.path, body))
        self.send_response_only(self.server.status)
        self.end_headers()

with socketserver.UnixStreamServer("tools.sock", Tools) as server:
    threading.Thread(target=server.serve_forever, daemon=True).start()
    env = {"PATH": os.environ["PATH"], "TARIBOY_TOOLS_SOCKET": server.server_address}
    server.status = 200
    for args, idle in [([], False), (["--idle"], True)]:
        subprocess.run([loop, "done", *args], env=env, check=True, timeout=5)
        if requests != [("/tools/loop/done", {"idle": idle})]:
            raise SystemExit(f"FAIL: loop.sh done {args} sent {requests}")
        requests.clear()

    server.status = 409
    for settings in [env, {"PATH": env["PATH"]}]:
        if subprocess.run([loop, "done"], env=settings, capture_output=True, timeout=5).returncode == 0:
            raise SystemExit("FAIL: loop.sh accepted rejected or unavailable completion")
PY

echo "OK: smoke harness contract requires Codex for full-smoke"
