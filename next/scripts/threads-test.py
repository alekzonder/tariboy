"""Exercise the CLI and two streaming clients against a private ACP double."""
import json
from pathlib import Path
import queue
import subprocess
import tempfile
import threading
import time


def exercise(tmp):
    cli = tmp / "tariboy"
    env = dict(HOME=str(tmp), PATH=f"{tmp}:/usr/bin:/bin", TARIBOY_SHELL_ENV="1",
               TARIBOY_BASE_DIR=str(tmp / "base"), TARIBOY_RUNTIME_DIR=str(tmp / "run"))
    (tmp / "opencode").symlink_to(Path("core/internal/testdata/opencode").resolve())

    def call(*args):
        return json.loads(subprocess.check_output([cli, "--json", *args], cwd=tmp, env=env, timeout=10))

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
        tid = call("thread", "create", "--harness", "opencode", "--cwd", ".")["id"]
        assert call("thread", "list", "--cwd", ".")[0]["id"] == tid
        assert call("thread", "update", tid, "--title", "test")["cwd"] == str(tmp)
        _, watch = stream("watch", "--json")
        watch('"status":"new"')
        repl, attach = stream("attach")
        attach("new")
        repl.stdin.write("reject\n")
        repl.stdin.flush()
        attach("rejected")
        watch("rejected")
        assert wait("ready")["reason"] == "rejected"
        call("thread", "send", tid, "private message")
        attach("Choices")
        watch("permission")
        repl.stdin.write("/exit\n")
        repl.stdin.flush()
        repl.wait(timeout=5)
        assert repl.returncode == 0
        wait("permission")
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
        assert "private message" not in (tmp / "base/logs/daemon.log").read_text()
    finally:
        stop_clients()
        if tid:
            for action in ("cancel", "remove"):
                subprocess.run([cli, "thread", action, tid], env=env, capture_output=True, timeout=10)
        call("daemon", "stop")


with tempfile.TemporaryDirectory(dir="/tmp", prefix="tc-") as work:
    subprocess.run(["go", "build", "-o", work + "/", "./cmd/tariboy", "./cmd/tariboyd",
                    "./cmd/tariboy-mail", "./cmd/tariboy-shim"], check=True)
    exercise(Path(work))
print("thread commands, two clients, restart, permission, cancellation and gap recovery passed")
