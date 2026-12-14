#!/usr/bin/env bash

# The daemon socket can answer before a module accepts requests.
# Bound each CLI call as well as the whole wait, including on macOS.
wait_for_tasks() {
  wait_for_module_read "$1" "$2" Tasks tasks list --limit 1 --json
}

wait_for_stores() {
  wait_for_module_read "$1" "$2" Stores store list --json
}

wait_for_module_read() {
  python3 -I - "$@" <<'PY'
import subprocess, sys, time

cli, socket, module, *args = sys.argv[1:]
command = [cli, "--socket", socket, *args]
deadline = time.monotonic() + 20
error = f"{module} read timed out"
while time.monotonic() < deadline:
    try:
        result = subprocess.run(command, timeout=min(2, deadline - time.monotonic()),
                                stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        if result.returncode == 0:
            sys.exit(0)
        error = result.stderr.decode(errors="replace").strip()
    except subprocess.TimeoutExpired:
        error = f"{module} read timed out"
    time.sleep(0.1)
sys.exit(f"{module} did not become ready on {socket}: {error}")
PY
}
