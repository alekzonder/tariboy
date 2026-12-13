#!/usr/bin/env bash

# The daemon socket can answer before the Tasks child accepts requests.
# Bound each CLI call as well as the whole wait, including on macOS.
wait_for_tasks() {
  python3 -I - "$1" "$2" <<'PY'
import subprocess, sys, time

cli, socket = sys.argv[1:]
command = [cli, "--socket", socket, "tasks", "list", "--limit", "1", "--json"]
deadline = time.monotonic() + 20
error = "Tasks read timed out"
while time.monotonic() < deadline:
    try:
        result = subprocess.run(command, timeout=min(2, deadline - time.monotonic()),
                                stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        if result.returncode == 0:
            sys.exit(0)
        error = result.stderr.decode(errors="replace").strip()
    except subprocess.TimeoutExpired:
        error = "Tasks read timed out"
    time.sleep(0.1)
sys.exit(f"Tasks did not become ready on {socket}: {error}")
PY
}
