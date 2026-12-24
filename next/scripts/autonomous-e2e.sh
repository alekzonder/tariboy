#!/usr/bin/env bash
# Build the minimal distribution first. Run only the programs just built.
set -euo pipefail
cd "$(dirname "$0")/.."
scripts=$PWD/scripts
tmp=$(mktemp -d /tmp/tb-e2e.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export GOWORK=off
mkdir "$tmp/bin"
make build-core BINDIR="$tmp/bin"
python3 -I - "$tmp/bin" <<'PY'
import os
from pathlib import Path
import sys

files = set(Path(sys.argv[1]).iterdir())
assert {p.name for p in files} == {"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"}, files
assert all(p.is_file() and os.access(p, os.X_OK) for p in files)
PY
make build-module echo BINDIR="$tmp/bin"

cd "$tmp"
mkdir image
printf 'proxy:\n  enabled: false\n' > external.yaml
printf 'schema_version: 4\ncapabilities:\n  - name: mail\nprompts:\n  - file: ./role.md\n' > image/Tariboyfile.yaml
echo exchange > image/role.md
cat > stub <<'STUB'
#!/bin/sh
set -eu
grep -q exchange "$1"
case "$TARIBOY_AGENT" in
    alice)
        echo started >> "$HOME/starts"
        read -r message
        tmail --json send --to agent:bob --text "$message" > "$HOME/temp"
        mv "$HOME/temp" "$HOME/request"
        until tmail inbox | grep -q pong; do sleep 0.05; done
        tmail --json inbox > "$HOME/replies"
        echo received-pong
        read -r done
        test "$done" = finish ;;
    bob)
        until tmail inbox | grep -q 'Hello, bob!'; do sleep 0.05; done
        tmail --json inbox > "$HOME/inbox"
        id=$(tmail inbox | awk '$2 == "agent:alice" {print $1}')
        exec tmail reply "$id" pong ;;
    *) exit 1 ;;
esac
STUB
chmod 700 stub

python3 -I - <<'PY'
from contextlib import contextmanager
import json
from pathlib import Path
import signal
import subprocess as sp
import time

root = Path.cwd()
base = root / "base"
runtime = root / "run"
env = dict(HOME=root, PATH="/usr/bin:/bin", TARIBOY_SHELL_ENV="1",
           TARIBOY_CONFIG=root / "external.yaml", TARIBOY_STUB_HARNESS=root / "stub",
           TARIBOY_BASE_DIR=base, TARIBOY_RUNTIME_DIR=runtime)
cli = root / "bin/tariboy"


def run(*args, check=True):
    return sp.run([cli, *args], env=env, capture_output=True, timeout=15, check=check)


def call(*args):
    result = run("--json", *args, check=False)
    assert result.returncode == 0, (args, result.stderr)
    return json.loads(result.stdout)


def wait(check):
    end = time.monotonic() + 15
    while not check():
        if time.monotonic() > end:
            raise TimeoutError(check)
        time.sleep(0.05)


@contextmanager
def stream(*args):
    with sp.Popen([cli, *args], env=env, stdin=sp.PIPE, stdout=sp.PIPE, bufsize=0) as proc:
        signal.alarm(30)
        try:
            yield proc
        finally:
            signal.alarm(0)
            proc.kill()


def timeout(*_):
    raise TimeoutError("timed out waiting for CLI output")


signal.signal(signal.SIGALRM, timeout)


def line(proc):
    value = proc.stdout.readline()
    assert value, proc.args
    return value


settings = ["--image", "sample", "--harness", "stub", "--permission-mode", "default", "--timeout-seconds", "60",
            "--capability", '["mail"]']


def launch(daemon):
    wait(lambda: any(runtime.glob("*/daemon.json")))
    assert call("daemon", "status")["pid"] == daemon.pid
    assert call("module", "list") == []
    assert not (base / "aiproxy").exists()
    missing = run("image", "build", ".", "--name", "sample", check=False)
    assert missing.returncode == 1 and b"Tariboyfile.yaml" in missing.stderr, missing
    assert b"Usage:" not in missing.stderr
    assert missing.stderr.count(b"Tariboyfile.yaml does not exist") == 1, missing
    invalid = root / "invalid"
    invalid.mkdir(exist_ok=True)
    (invalid / "Tariboyfile.yaml").write_text("schema_version: 4\nprompts:\n  - file: ./private-123.md\n")
    bad = run("--json", "image", "build", invalid, "-n", "sample", check=False)
    assert bad.returncode == 1 and not bad.stdout and b"private-123" not in bad.stderr, bad
    diagnostic = json.loads(bad.stderr)
    assert diagnostic["error"]["code"] == "image.prompt_not_found", diagnostic
    assert diagnostic["error"]["field"] == "prompts[0].file" and diagnostic["request_id"], diagnostic
    job = str(diagnostic["operation_id"])
    stored = call("operation", "inspect", job)
    assert stored["diagnostic"]["error"] == diagnostic["error"], stored
    assert stored["request_id"] == diagnostic["request_id"]
    assert b"private-123" not in run("operation", "logs", job, "--debug").stdout
    assert b"private-123" not in run("daemon", "logs").stdout
    for path in base.glob("core.db*"):
        assert b"private-123" not in path.read_bytes(), path
    call("image", "build", root / "image", "--name", "sample")
    with stream("--json", "--watch", "agent", "list") as watch:
        assert json.loads(line(watch)) == []
        call("agent", "create", "alice", *settings, "--interactive")
        assert [a["name"] for a in json.loads(line(watch))] == ["alice"]
    iteration = call("iteration", "start", "alice")["id"]
    wait(Path("starts").exists)
    return iteration


def exchange(iteration):
    permissions = '{"methods":["core.mail.send"],"subscriptions":["core.agent.created"]}'
    call("module", "install", root / "bin/modules/echo", "--approved", permissions)
    call("module", "enable", "echo")
    assert call("echo", "ping") == "pong"
    assert call("rpc", "call", "echo.messages.ping", "{}") == "pong"
    call("agent", "create", "bob", *settings)
    with stream("iteration", "attach", iteration) as terminal:
        terminal.stdin.write(b"ping\n")
        wait(Path("request").exists)
        bob = call("iteration", "start", "bob")["id"]
        while b"received-pong" not in line(terminal):
            pass
        terminal.stdin.write(b"finish\n")
        wait(lambda: call("iteration", "get", iteration)["status"] != "running")
        assert terminal.wait(timeout=5) == 0
    wait(lambda: call("iteration", "get", bob)["status"] != "running")
    for agent, expected in (("alice", iteration), ("bob", bob)):
        row, = call("iteration", "list", agent)
        journal = call("iteration", "logs", expected)
        assert "[shim]" in journal and "[core]" in journal, journal
        assert row["id"] == expected and row["status"] == "completed", row
    assert Path("starts").read_text() == "started\n"
    request, = json.loads(Path("request").read_text())
    reply, = json.loads(Path("replies").read_text())
    assert request["text"] == "ping" and request["iteration_id"] == iteration
    assert reply["text"] == "pong" and reply["iteration_id"] == bob
    assert reply["in_reply_to"] == request["id"]
    inbox = json.loads(Path("inbox").read_text())
    assert sorted((m["from"], m["text"]) for m in inbox) == [
        ("agent:alice", "ping"), ("module:echo", "Hello, bob!")]
    assert isinstance(call("module", "logs", "echo"), str)
    call("module", "disable", "echo")
    assert run("echo", "ping", check=False).returncode != 0
    assert all(m["name"] != "echo.messages.ping" for m in call("rpc", "methods"))
    assert not call("module", "inspect", "echo")["running"]
    call("module", "uninstall", "echo")
    assert call("module", "list") == []


run("help")
offline = run("agent", "list", check=False)
assert offline.returncode and b"tariboy daemon start" in offline.stderr, offline
assert not base.exists() and not runtime.exists()
base.mkdir()
legacy = base / "legacy"
legacy.write_text("untouched")
failure = run("daemon", "start", check=False)
if failure.returncode == 0:
    run("daemon", "stop")
assert failure.returncode and b"missing VERSION" in failure.stderr, failure
assert list(base.iterdir()) == [legacy] and legacy.read_text() == "untouched"
legacy.unlink()
# Kill only a direct child. The CLI controls subsequent instances by private RPC.
with sp.Popen([root / "bin/tariboyd"], env=env) as daemon:
    try:
        iteration = launch(daemon)
    finally:
        daemon.kill()
try:
    first = call("daemon", "start")
    call("daemon", "restart")
    assert call("daemon", "status")["instance"] != first["instance"]
    exchange(iteration)
except BaseException:
    for name in ("alice", "bob"):
        run("agent", "stop", name, check=False)
    raise
finally:
    run("daemon", "stop")
assert call("daemon", "status")["status"] == "stopped"
print("isolated distribution, watch, restarts, terminal, mail and Echo passed")
PY
python3 -I "$scripts/operations-test.py"
