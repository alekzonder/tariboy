"""Exercise the CLI and two streaming clients against a private ACP double."""
import json
from pathlib import Path
import queue
import select
import shutil
import subprocess
import tempfile
import threading
import time
from uuid import UUID


def check_id(value, prefix):
    kind, _, raw = value.partition("_")
    assert kind == prefix and raw, value
    parsed = UUID(raw)
    assert parsed.version == 4 and str(parsed) == raw, value


def check_telemetry(tmp):
    directory = tmp / "base/logs/telemetry"

    def read(name):
        data = (directory / name).read_text()
        for marker in ("private message", "private role", "NotAKey", str(tmp)):
            assert marker not in data, marker
        return [json.loads(line) for line in data.splitlines()]

    logged = {(r.get("trace_id"), r.get("span_id")) for r in read("logs.jsonl")}
    spans = {(s["trace_id"], s["span_id"]): s for s in read("spans.jsonl")}

    def parent(span):
        key = (span.get("trace_id"), span.get("parent_span_id"))
        return spans.get(key, {}) if key in logged else {}

    linked = set()
    for key in logged & spans.keys():
        span = spans[key]
        caller = parent(span)
        if caller.get("name") == "rpc." + span["name"] and parent(caller).get("name") == "cli.rpc.call":
            linked.add(span["name"])
        if span["name"] == "rpc.daemon.stream" and caller.get("name") == "cli.stream.subscribe":
            linked.add(span["name"])
    assert {"core.agent.create", "core.iteration.start", "core.thread.send", "rpc.daemon.stream"} <= linked, linked


def exercise(tmp):
    cli = tmp / "tariboy"
    env = dict(HOME=str(tmp), PATH=f"{tmp}:/usr/bin:/bin", TARIBOY_SHELL_ENV="1",
               TARIBOY_BASE_DIR=str(tmp / "base"), TARIBOY_RUNTIME_DIR=str(tmp / "run"))
    config = tmp / "config.yaml"
    config.write_text("tracing:\n  enabled: true\n")
    env["TARIBOY_CONFIG"] = str(config)
    (tmp / "tmux").symlink_to(shutil.which("tmux"))
    (tmp / "opencode").symlink_to(Path("core/internal/testdata/opencode").resolve())

    def call(*args):
        return json.loads(subprocess.check_output([cli, "--json", *args], cwd=tmp, env=env, timeout=10))

    def reject(*args):
        result = subprocess.run([cli, "--json", *args], cwd=tmp, env=env, capture_output=True, timeout=10)
        assert result.returncode and b"private" not in result.stderr, result
        return result.stderr

    stub = tmp / "stub"
    stub.write_text("#!/bin/sh\nstty -echo\necho ready\nwhile IFS= read -r line; do printf 'got [%s]\\n' \"$line\"; done\n")
    stub.chmod(0o700)
    env["TARIBOY_STUB_HARNESS"] = str(stub)
    clients = []

    def stop_clients():
        for client in clients:
            if client.poll() is None:
                client.kill()
            client.wait()
        clients.clear()

    def stream(*args):
        client = subprocess.Popen([cli, "thread", *args, tid], cwd=tmp, env=env, text=True,
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        clients.append(client)
        output = queue.Queue()

        def read():
            for line in client.stdout:
                output.put(line)

        threading.Thread(target=read, daemon=True).start()

        def expect(text):
            while True:
                line = output.get(timeout=10)
                if text in line:
                    return line

        return client, expect

    def wait(status):
        for _ in range(100):
            row = call("thread", "get", tid)
            if row["status"] == status:
                return row
            time.sleep(0.05)
        raise AssertionError(row)

    call("daemon", "start")
    tid = None
    try:
        assert len(call("harness", "list")) == 3
        assert call("harness", "inspect", "opencode")["Installed"]
        inspected = call("harness", "inspect", "opencode", "--mode", "tmux",
                         "--model", "custom/alias", "--refresh", "--cwd", ".")
        assert inspected["Mode"] == "tmux" and inspected["Model"] == "custom/alias"
        assert inspected["Fields"]["model"]["Values"] == ["custom/alias"], inspected
        for args, flag in [(("harness", "inspect"), "--refresh"),
                           (("iteration", "send-keys"), "--items"),
                           (("iteration", "screen"), "tmux")]:
            assert flag in subprocess.check_output([cli, *args, "--help"], cwd=tmp, env=env, text=True)
        tid = call("thread", "create", "--harness", "opencode", "--permission-mode", "default", "--cwd", ".")["id"]
        check_id(tid, "thread")
        assert call("thread", "list", "--cwd", ".")[0]["id"] == tid
        assert call("thread", "update", tid, "--title", "test")["cwd"] == str(tmp)
        call("thread", "archive", tid)
        assert call("thread", "list") == []
        assert call("thread", "list", "--scope", "archived", "--query", "EST")[0]["id"] == tid
        assert call("thread", "page", "--scope", "archived", "--query", tid)["total"] == 0
        call("thread", "restore", tid)
        assert call("thread", "list")[0]["id"] == tid
        _, watch = stream("watch", "--json")
        watch('"status":"new"')
        repl, attach = stream("attach")
        attach("new")
        repl.stdin.write("reject\n")
        repl.stdin.flush()
        attach("rejected")
        watch("rejected")
        assert wait("ready")["reason"] == "rejected"
        repl.stdin.write(" reject \n")
        repl.stdin.flush()
        attach("Choices")
        watch("permission")
        repl.stdin.write("/cancel \n")
        repl.stdin.flush()
        wait("ready")
        call("thread", "send", tid, "private message")
        attach("Choices")
        watch("permission")
        repl.stdin.write("/exit \n")
        repl.stdin.flush()
        repl.wait(timeout=5)
        assert repl.returncode == 0
        pending = wait("permission")
        check_id(pending["run_id"], "run")
        check_id(pending["request_id"], "req")
        check_id(pending["permissions"][0]["PermissionID"], "perm")
        call("daemon", "restart")
        watch('"gap":true')
        watch('"status":"permission"')
        call("thread", "cancel", tid)
        wait("ready")
        call("thread", "send", tid, "private message")
        request = wait("permission")["permissions"][0]["PermissionID"]
        repl, attach = stream("attach")
        attach(request)
        repl.stdin.write(f"/respond {request} deny\n")
        repl.stdin.flush()
        wait("ready")
        repl.stdin.write("/exit\n")
        repl.stdin.flush()
        repl.wait(timeout=5)
        _, replay = stream("watch", "--json")
        replay('"gap":true')
        replay('"history"')
        stop_clients()
        call("thread", "send", tid, "another message")
        request = wait("permission")["permissions"][0]["PermissionID"]
        call("thread", "respond", tid, request, "deny")
        run = wait("ready")["run_id"]
        call("thread", "unload", tid)
        stale = subprocess.run([cli, "thread", "history", tid, "--run-id", run],
                               env=env, capture_output=True, timeout=5)
        assert stale.returncode and b"thread.busy" in stale.stderr
        wait("unloaded")

        assert call("thread", "history", tid)[0]["Text"] == "history"
        call("thread", "remove", tid)
        tid = None
        assert call("thread", "list") == []
        image = tmp / "image"
        image.mkdir()
        (image / "role.md").write_text("private role")
        (image / "Tariboyfile.yaml").write_text("schema_version: 4\nprompts:\n  - file: ./role.md\n")
        call("image", "build", str(image), "--name", "demo")
        call("agent", "create", "alice", "--image", "demo", "--harness", "opencode", "--permission-mode", "default",
             "--cwd", str(tmp), "--execution-mode", "session", "--session-policy", "persistent",
             "--timeout-seconds", "20")
        (tmp / "mode").write_text("steer")
        iid = call("iteration", "start", "alice")["id"]
        check_id(iid, "iter")
        for _ in range(100):
            if (tmp / iid).exists():
                break
            time.sleep(.05)
        call("daemon", "restart")
        assert call("iteration", "status", iid)["running"]
        assert b"tmux" in reject("iteration", "screen", iid)
        call("iteration", "send", iid, "private message")
        for _ in range(100):
            if call("iteration", "get", iid)["status"] == "completed":
                break
            time.sleep(.05)
        assert call("iteration", "history", iid)["scope"] == "session"
        assert "completed" in call("iteration", "logs", iid, "core")
        assert "[shim] opening session" in call("iteration", "logs", iid)
        assert call("agent", "get", "alice")["session_id"] == "native"
        call("agent", "session", "reset", "alice")
        assert "session_id" not in call("agent", "get", "alice")
        threads = call("thread", "list")
        assert len(threads) == 1 and threads[0]["agent"] == "alice"
        assert threads[0]["id"] == call("iteration", "get", iid)["thread_id"]
        assert b"finished" in reject("iteration", "screen", iid)
        call("agent", "create", "terminal", "--image", "demo", "--harness", "stub", "--permission-mode", "default",
             "--cwd", str(tmp), "--execution-mode", "tmux", "--timeout-seconds", "20")
        iid = call("iteration", "start", "terminal")["id"]
        try:
            def screen(expected):
                for _ in range(100):
                    snap = subprocess.run([cli, "--json", "iteration", "screen", iid], cwd=tmp,
                                          env=env, capture_output=True, timeout=10)
                    data = json.loads(snap.stdout) if not snap.returncode else ""
                    if expected in data:
                        return
                    time.sleep(.05)
                raise AssertionError(data)

            screen("ready")
            for _ in range(2):
                client = subprocess.Popen([cli, "iteration", "attach", iid], cwd=tmp, env=env,
                                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0)
                clients.append(client)
                assert select.select([client.stdout], [], [], 5)[0] and client.stdout.read(1)
            call("iteration", "resize", iid, "120", "40")
            clients[-1].communicate(b"\x1d", timeout=5)
            assert clients[-1].returncode == 0
            call("iteration", "resize", iid, "100", "30")
            assert b"Invalid" in reject("iteration", "send-keys", iid, "--items",
                                        '[{"text":"private"},{"key":"NotAKey"}]')
            call("iteration", "send-keys", iid, "--items", '[{"text":"Enter"}]')
            call("iteration", "send-keys", iid, "--items", '[{"text":" ✓ "},{"key":"Enter"}]')
            screen("got [Enter ✓ ]")
            call("iteration", "send", iid, " private message ")
            screen("got [ private message ]")
            survivor = clients[-2].stdout
            deadline = time.monotonic() + 5
            target = b"private message"
            tail = b""
            while True:
                remaining = deadline - time.monotonic()
                assert remaining > 0 and select.select([survivor], [], [], remaining)[0], tail
                chunk = survivor.read(4096)
                assert chunk, tail
                if target in tail + chunk:
                    break
                tail = (tail + chunk)[1 - len(target):]
        finally:
            call("iteration", "cancel", iid)
        assert "private message" not in (tmp / "base/logs/daemon.log").read_text()
    finally:
        stop_clients()
        if tid:
            for action in ("cancel", "remove"):
                subprocess.run([cli, "thread", action, tid], env=env, capture_output=True, timeout=10)
        call("daemon", "stop")
    check_telemetry(tmp)


with tempfile.TemporaryDirectory(dir="/tmp", prefix="tc-") as work:
    subprocess.run(["go", "build", "-o", work + "/", "./cmd/tariboy", "./cmd/tariboyd",
                    "./cmd/tariboy-mail", "./cmd/tariboy-shim"], check=True)
    exercise(Path(work))
print("thread commands, two clients, restart, permission, cancellation and gap recovery passed")
