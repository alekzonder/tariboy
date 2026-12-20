"""Run against the distribution and Echo built in autonomous-e2e's temporary root."""
import json
from pathlib import Path
import signal
import subprocess as sp
import time

root = Path.cwd()
base = root / "ops-data"
runtime = root / "ops-run"
env = dict(HOME=root, PATH="/usr/bin:/bin", TARIBOY_SHELL_ENV="1",
           TARIBOY_CONFIG=root / "external.yaml", TARIBOY_BASE_DIR=base,
           TARIBOY_RUNTIME_DIR=runtime)
cli = root / "bin/tariboy"


def run(*args, expected=0):
    p = sp.run([cli, *map(str, args)], env=env, capture_output=True, timeout=15)
    assert p.returncode == expected, (args, p)
    return p


def call(*args):
    return json.loads(run("--json", *args).stdout)


def wait(check):
    end = time.monotonic() + 15
    while not check():
        if time.monotonic() > end:
            raise TimeoutError(check)
        time.sleep(0.05)


def inspect(job):
    return call("operation", "inspect", job)


def background():
    job = call("echo", "count", "--steps", 100, "--delay-ms", 100, "--detach")["operation_id"]
    wait(lambda: inspect(job)["seq"] >= 2)
    return job


def check_operations():
    assert call("operation", "list") == []
    assert call("module", "list") == []
    p = run("image", "build", "image", "-n", "basic", "-v")
    assert b"#" in p.stderr and b"Digest " in p.stdout, p
    job = call("image", "build", "image", "-n", "basic", "--detach")["operation_id"]
    run("operation", "follow", job)
    status = inspect(job)
    assert status["status"] == "succeeded" and status["result"]["name"] == "basic", status
    events = call("operation", "logs", job, "--debug")
    assert [e["seq"] for e in events] == list(range(1, status["seq"] + 1)), events
    assert any(e["level"] == "DEBUG" for e in events), events
    assert run("daemon", "logs", "--operation", job).stdout
    assert run("daemon", "logs", "--request", status["request_id"]).stdout
    assert call("operation", "cleanup", "--dry-run")["logs"] == 0
    assert len(call("operation", "list")) == 2

    package = root / "bin/modules/echo"
    permissions = json.loads((package / "module.json").read_text())["permissions"]
    call("module", "install", package, "--approved", json.dumps(permissions))
    call("module", "enable", "echo")
    assert b"--steps" in run("echo", "count", "--help").stdout
    assert call("echo", "count", "--steps", 2) == {"count": 2}
    job = background()
    with sp.Popen([cli, "operation", "follow", str(job)], env=env, stdout=sp.PIPE, stderr=sp.PIPE) as p:
        try:
            time.sleep(0.5)
            p.send_signal(signal.SIGINT)
            assert p.wait(timeout=5) == 130
        finally:
            p.kill()
    assert inspect(job)["status"] == "running"
    call("operation", "cancel", job)
    wait(lambda: inspect(job)["status"] == "canceled")
    lost = background()
    call("module", "disable", "echo")
    wait(lambda: inspect(lost)["status"] == "failed")
    call("module", "enable", "echo")
    return background()


with sp.Popen([root / "bin/tariboyd"], env=env) as daemon:
    try:
        wait(lambda: any(runtime.glob("*/daemon.json")))
        assert call("daemon", "status")["pid"] == daemon.pid
        interrupted = check_operations()
    finally:
        daemon.kill()
try:
    call("daemon", "start")
    assert inspect(interrupted)["status"] == "interrupted"
    assert call("operation", "list")[0]["id"] == interrupted
    call("module", "uninstall", "echo")
    assert call("module", "list") == []
finally:
    run("daemon", "stop")
print("operations, late follow, cancellation, private progress and interruption passed")
