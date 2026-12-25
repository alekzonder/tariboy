"""Run only an isolated daemon and a fake provider. No external traffic."""
import base64
import http.client
import http.server
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import threading
import time


class Provider(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/v1/responses" or self.headers.get("Authorization") != "Bearer private-key":
            self.send_error(403)
            return
        if self.headers.get("Transfer-Encoding") == "chunked":
            while size := int(self.rfile.readline(), 16):
                self.rfile.read(size + 2)
            self.rfile.readline()
        else:
            self.rfile.read(int(self.headers["Content-Length"]))
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"usage":{"input_tokens":10,"output_tokens":5}}')

    def log_message(self, *_):
        pass


def wait(check, daemon):
    for _ in range(500):
        if daemon.poll() is not None:
            raise RuntimeError(f"daemon exited early, status {daemon.returncode}")
        if check():
            return
        time.sleep(0.03)
    raise RuntimeError("timeout waiting for isolated daemon")


def call(path, method, **params):
    c = http.client.HTTPConnection("local")
    c.sock = socket.socket(socket.AF_UNIX)
    c.sock.settimeout(5)
    try:
        c.sock.connect(str(path))
        data = json.dumps(dict(jsonrpc="2.0", method=method, id=1, params=params))
        c.request("POST", "/rpc", data, {"Content-Type": "application/json"})
        response = json.load(c.getresponse())
        if "error" in response:
            raise RuntimeError(f"{method} failed: {response['error']}")
        return response["result"]
    finally:
        c.close()


def exercise(tmp, port):
    base = tmp / "base"
    runtime = tmp / "run"
    env = dict(HOME=str(tmp), PATH=f"{tmp}:/usr/bin:/bin", TARIBOY_SHELL_ENV="1",
               TARIBOY_RUNTIME_DIR=str(runtime), TARIBOY_BASE_DIR=str(base))
    binary = tmp / "tariboyd"
    base.mkdir(mode=0o700)
    (base / "legacy").touch()
    failure = subprocess.run([binary], env=env, capture_output=True, timeout=5)
    assert failure.returncode and b"missing VERSION" in failure.stderr
    assert list(base.iterdir()) == [base / "legacy"] and not runtime.exists()
    (base / "legacy").unlink()
    env["OPENAI_API_KEY"] = "private-key"
    (tmp / "opencode").symlink_to(Path("core/internal/testdata/opencode").resolve())
    env["OPENCODE_CONFIG_CONTENT"] = json.dumps({
        "provider": {"custom": {"npm": "@ai-sdk/openai", "options": {"baseURL": f"http://127.0.0.1:{port}/v1"}}}
    })
    config = tmp / "external.yaml"
    config.write_text(f"""proxy:
  openai_url: http://127.0.0.1:{port}/v1
  input_per_million: 1
  output_per_million: 2
""")
    image = tmp / "image"
    image.mkdir()
    (image / "Tariboyfile.yaml").write_text("schema_version: 4\nprompts:\n  - file: ./role.md\n")
    (image / "role.md").write_text("test")
    stub = tmp / "codex"
    stub.write_text("""#!/bin/sh
set -eu
if [ "$1" = --help ]; then echo --config; exit; fi
test "$1" = exec
for arg; do
  case "$arg" in model_providers.tariboy.base_url=*) OPENAI_BASE_URL=$(printf '%s' "${arg#*=}" | tr -d '"');; esac
done
test "$OPENAI_API_KEY" = private-key
fetch() { curl -H "Authorization: Bearer $OPENAI_API_KEY" --noproxy '*' -fsS --max-time 4 -d '{"input":"private-prompt"}' "$OPENAI_BASE_URL/responses" >/dev/null; }
fetch
touch "$HOME/ready"
while ! test -f "$HOME/resume"; do sleep 0.05; done
fetch
""")
    stub.chmod(0o700)
    for phase in ("initial", "first", "restart"):
        args = [binary, "--config", config]
        daemon = subprocess.Popen(args, env=env)
        try:
            def ready():
                return any(json.loads(p.read_bytes())["pid"] == daemon.pid for p in runtime.glob("*/daemon.json"))
            wait(ready, daemon)
            path, = runtime.glob("*/rpc.sock")
            identity = call(path, "daemon.status")
            assert identity["pid"] == daemon.pid
            assert identity["instance"].startswith("daemon_")
            if phase == "initial":
                assert call(path, "daemon.usage")["requests"] == 0
                assert not call(path, "core.module.list")
                call(path, "core.image.build", source=str(image), name="sample")
                call(path, "core.agent.create", name="alice", image="sample", harness="codex", execution_mode="exec", timeout_seconds=45)
            elif phase == "first":
                iteration = call(path, "core.iteration.start", name="alice")["id"]
                wait((tmp / "ready").exists, daemon)
                daemon.kill()
                daemon.wait(timeout=5)
                continue
            else:
                (tmp / "resume").touch()
                wait(lambda: call(path, "core.iteration.get", id=iteration)["status"] != "running", daemon)
                rows = call(path, "core.iteration.list", name="alice")
                assert len(rows) == 1 and rows[0]["status"] == "completed", rows
                usage = call(path, "daemon.usage", agent="alice", iteration=iteration)
                assert usage["requests"] == 2 and usage["cost_usd"] == 0.00004, usage

                def cli(*args):
                    output = subprocess.check_output([tmp / "tariboy", "--json", *args], env=env, timeout=5)
                    return json.loads(output)

                agent = cli("agent", "create", "bob", "--image", "sample", "--harness", "codex", "--interactive", "0")
                assert agent["execution_mode"] == "session" and agent["session_policy"] == "fresh", agent
                agent = cli("agent", "update", "bob", "--interactive", "0")
                assert agent["execution_mode"] == "exec", agent
                owner = ["--agent", "alice", "--iteration", iteration]
                calls = cli("transcript", *owner)["calls"]
                assert len(calls) == 2 and all("request" not in row for row in calls)
                cli("daemon", "reindex")
                raw = cli("transcript", *owner, "--after", str(calls[0]["id"]), "--raw")["calls"]
                assert len(raw) == 1 and base64.b64decode(raw[0]["request"]) == b'{"input":"private-prompt"}'
                assert cli("daemon", "usage", *owner) == usage

                tid = cli("thread", "create", "--harness", "opencode", "--cwd", str(tmp),
                          "--permission-mode", "default")["id"]
                try:
                    for turn in range(1, 4):
                        cli("thread", "send", tid, "test-model-request")
                        wait(lambda: cli("thread", "get", tid)["status"] == "ready", daemon)
                        data = cli("daemon", "usage", "--thread", tid)
                        assert data["requests"] == turn and data["output_tokens"] == turn * 5, data
                        if turn == 2:
                            cli("thread", "unload", tid)
                    cli("daemon", "reindex")
                    assert len(cli("transcript", "--thread", tid)["calls"]) == 3
                    assert cli("daemon", "usage", "--thread", tid) == data
                finally:
                    cli("thread", "unload", tid)
            call(path, "daemon.shutdown", instance=identity["instance"])
            assert daemon.wait(timeout=8) == 0
        finally:
            if daemon.poll() is None:
                daemon.kill()
                daemon.wait()
    log = (base / "logs/daemon.log").read_text()
    assert "private-prompt" not in log and "private-key" not in log and str(image) not in log
    records = [json.loads(line) for line in log.splitlines()]
    requests = [r["request_id"] for r in records if r["message"] == "RPC request"]
    assert len(set(requests)) == len(requests) >= 3
    assert all(r.startswith("req_") for r in requests)
    offline = subprocess.check_output(
        [tmp / "tariboy", "daemon", "logs", "--json", "--level", "info",
         "--component", "rpc", "--request", requests[-1], "--tail", "1", "--since", "1h"],
        env=env, timeout=5)
    assert json.loads(offline)["request_id"] == requests[-1]


with tempfile.TemporaryDirectory(dir="/tmp", prefix="tb-d-") as work:
    subprocess.run(["go", "build", "-o", work + "/",
                    "./cmd/tariboy", "./cmd/tariboyd", "./cmd/tariboy-mail", "./cmd/tariboy-shim"], check=True)
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Provider) as provider:
        threading.Thread(target=provider.serve_forever, daemon=True).start()
        try:
            exercise(Path(work), provider.server_port)
        finally:
            provider.shutdown()
print("daemon restart and proxy accounting passed")
