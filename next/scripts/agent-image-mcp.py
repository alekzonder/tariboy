"""Exercise installed Codex and OpenCode with a private daemon and local Responses API."""
import http.server
import json
import os
from pathlib import Path
import queue
import subprocess
import tempfile
import threading
import time
from uuid import uuid4


class Provider(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.calls.append((self.path, self.headers.get("Authorization"), bool(body.get("tools"))))
        call = None
        if body.get("tools"):  # OpenCode also asks for a title in the background.
            response = queue.Queue()
            self.server.requests.put((body, response))
            call = response.get(timeout=120)
            if call == "cancel":
                return

        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def event(name, **fields):
            name = "response." + name
            data = json.dumps(dict(type=name, **fields))
            self.wfile.write(f"event: {name}\ndata: {data}\n\n".encode())

        meta = dict(id="resp_" + uuid4().hex, model="gpt-5.4", created_at=1)
        event("created", response=dict(meta, status="in_progress"))
        if call:
            args = json.dumps(call.pop("arguments"))
            item = dict(call, type="function_call", arguments="")
            event("output_item.added", output_index=0, item=item)
            event("function_call_arguments.delta", output_index=0, item_id=item["id"], delta=args)
            event("function_call_arguments.done", output_index=0, item_id=item["id"], arguments=args)
            item["arguments"] = args
        else:
            item = dict(type="message", id="msg_" + uuid4().hex, role="assistant", content=[])
            event("output_item.added", output_index=0, item=item)
            event("output_text.delta", item_id=item["id"], output_index=0, content_index=0, delta="OK")
            item.update(status="completed", content=[dict(type="output_text", text="OK", annotations=[])])
        event("output_item.done", output_index=0, item=item)
        usage = dict(input_tokens=20, output_tokens=4, total_tokens=24)
        event("completed", response=dict(meta, status="completed", output=[item], usage=usage))


def has_echo(body, codex):
    if codex:
        return any(tool.get("name") == "mcp__tb_example"
                   and any(t["name"] == "echo" for t in tool["tools"]) for tool in body["tools"])
    # On resume, earlier namespace announcements remain in the history.
    for msg in reversed(body["input"]):
        if msg.get("role") == "developer" and "tb_example" in str(msg["content"]):
            return "no longer available" not in str(msg["content"])
    return False


def exercise(home, server):
    cli = Path("bin/tariboy").resolve()
    work = home / "work"
    url = f"http://127.0.0.1:{server.server_port}/v1"
    configs = {
        home / ".codex/auth.json": json.dumps({"OPENAI_API_KEY": "codex-fixture-key"}),
        home / ".codex/config.toml": f"""model = "gpt-5.4"
model_provider = "fixture"
check_for_update_on_startup = false
[model_providers.fixture]
name = "fixture"
base_url = "{url}"
wire_api = "responses"
""",
        home / ".config/opencode/opencode.json": "{}\n",
        work / ".codex/config.toml": "# project\n",
        work / "opencode.json": "{}\n",
    }
    for path, content in configs.items():
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content)
    provider = dict(npm="@ai-sdk/openai", name="fixture", options=dict(baseURL=url, apiKey="opencode-fixture-key"),
                    models={"gpt-5.4": dict(name="gpt-5.4")})
    opencode = dict(enabled_providers=["fixture"], model="fixture/gpt-5.4",
                    small_model="fixture/gpt-5.4", provider=dict(fixture=provider))
    env = dict(HOME=str(home), PATH=f"{cli.parent}:{os.environ['PATH']}", TARIBOY_SHELL_ENV="1",
               TARIBOY_BASE_DIR=str(home / "base"), TARIBOY_RUNTIME_DIR=str(home / "run"),
               OPENCODE_DISABLE_AUTOUPDATE="1", OPENCODE_DISABLE_MODELS_FETCH="1",
               OPENCODE_CONFIG_CONTENT=json.dumps(opencode))

    def call(*args):
        return json.loads(subprocess.check_output([cli, "--json", *args], env=env, cwd=home, timeout=30))

    def servers():
        procs = subprocess.check_output(["ps", "-axww", "-o", "pid=,command="], errors="replace")
        return {p.split()[0] for p in procs.splitlines()
                if f"python3 {home}/base/images/snapshots/" in p and "/mcp/example/server" in p}

    def request(iid):
        for _ in range(120):
            try:
                return server.requests.get(timeout=.5)
            except queue.Empty:
                row = call("iteration", "get", iid)
                assert row["status"] == "running", (iid, row["status"], row.get("reason"))
        raise AssertionError(f"no model request for {iid}")

    def wait(iid):
        for _ in range(300):
            row = call("iteration", "get", iid)
            if row["status"] != "running":
                return row
            time.sleep(.1)
        raise AssertionError(f"iteration {iid} timed out")

    active = set()
    audited = {}

    def accounting(agent, iid, canceled):
        owner = ("--agent", agent, "--iteration", iid)
        usage = call("daemon", "usage", *owner)
        calls = call("transcript", *owner)["calls"]
        # A canceled request reaches the server but receives no stream or usage.
        charged = len(calls) - int(canceled)
        assert usage["requests"] == charged > 0, (agent, usage)
        assert usage["input_tokens"] == charged * 20, (agent, usage)
        assert usage["output_tokens"] == charged * 4, (agent, usage)
        assert all(c["route"] == "/v1/responses" for c in calls)
        assert sum(c["status"] == "ok" for c in calls) == charged
        return usage

    def turn(agent, *, echo=True, parallel=None, cancel=False, fork=False):
        before = servers()
        marker = uuid4().hex
        prompt = f"Check tools for {marker}"
        if fork:
            source = call("agent", "get", agent)["current_thread_id"]
            iid = call("thread", "fork", source, "--prompt", prompt)["iteration_id"]
        else:
            iid = call("iteration", "start", agent, "--prompt", prompt)["id"]
        active.add(iid)
        codex = agent.startswith("codex")
        body, reply = request(iid)
        current, = [msg for msg in body["input"] if marker in str(msg)]
        assert current.get("role") == "user", agent
        assert has_echo(body, codex) == echo, agent
        native = codex and not agent.endswith("-exec")
        assert ("## Image skills" in str(current)) == (codex and not native), agent
        if native:
            digest = call("agent", "get", agent)["digest"]
            catalog = str([msg for msg in body["input"] if msg.get("role") == "developer"])
            assert "- mail:" in catalog and "/mail/SKILL.md" in catalog, agent
            assert f"/snapshots/{digest}/skills" in catalog, agent
            assert catalog.count("/snapshots/") == catalog.count(f"/snapshots/{digest}/skills"), agent
        else:
            assert "Process Tariboy mail with tmail" in str(body), agent
        if echo:
            # The fixture alone knows the challenge. Require the exact tool output.
            nonce = uuid4().hex
            call_id = "call_" + uuid4().hex
            tool = (dict(namespace="mcp__tb_example", name="echo", arguments=dict(text=nonce))
                    if codex else dict(name="execute", arguments=dict(
                        code=f'return await tools.tb_example.echo({{text:"{nonce}"}})')))
            reply.put(dict(tool, id="fc_" + uuid4().hex, call_id=call_id))
            body, reply = request(iid)
            output, = [item["output"] for item in body["input"]
                       if item["type"] == "function_call_output" and item["call_id"] == call_id]
            texts = [item["text"] for item in output] if isinstance(output, list) else [output]
            assert f"tariboy {nonce}" in texts, agent
            assert len(servers() - before) == 1, agent
        else:
            assert servers() == before, agent
        if parallel:
            turn(parallel, echo=False)
        if cancel:
            call("iteration", "cancel", iid)
        else:
            reply.put(None)
        row = wait(iid)
        active.remove(iid)
        if cancel:
            reply.put("cancel")
        assert row["status"] == ("canceled" if cancel else "completed"), (agent, row["status"])
        for _ in range(50):
            if servers() == before:
                break
            time.sleep(.1)
        else:
            raise AssertionError(f"{agent} changed the active servers after exit")
        for path, content in configs.items():
            assert path.read_text() == content, path
        audited[agent, iid, cancel] = accounting(agent, iid, cancel)
        return row.get("session_id")

    call("daemon", "start")
    try:
        images = Path("store/images").resolve()
        for image in ("example-mcp", "basic"):
            call("image", "build", images / image, "-t", image)
        for harness in ("codex", "opencode"):
            print(f"Testing {harness}", flush=True)
            first = len(server.calls)
            plain, batch, session = (harness + suffix for suffix in ("-basic", "-exec", "-session"))
            options = ("--harness", harness, "--permission-mode", "default", "--cwd", work, "--timeout-seconds", "120")
            call("agent", "create", plain, "--image", "basic", *options)
            call("agent", "create", batch, "--image", "example-mcp", "--execution-mode", "exec", *options)
            row = call("agent", "create", session, "--image", "example-mcp",
                       "--session-policy", "persistent", *options)
            assert row["execution_mode"] == "session"
            turn(batch)
            sid = turn(session, parallel=plain)
            resumed = turn(session)
            if harness == "codex":
                forked = turn(session, fork=True)
                assert forked and forked != resumed
            call("agent", "assign", session, "basic")
            call("agent", "session", "reset", session)
            reassigned = turn(session, echo=False)
            assert sid and sid == resumed and reassigned and sid != reassigned, harness
            turn(batch, cancel=True)
            call("agent", "assign", plain, "example-mcp")
            turn(plain, cancel=True)
            sent = server.calls[first:]
            assert all(path == "/v1/responses" and auth == f"Bearer {harness}-fixture-key"
                       for path, auth, _ in sent), harness
            if harness == "opencode":
                assert any(not tools for _, _, tools in sent), "missing title request"
        usage = call("daemon", "usage")
        canceled = sum(cancel for _, _, cancel in audited)
        assert usage["requests"] + canceled == len(server.calls), (usage, len(server.calls))
        for _ in range(2):
            call("daemon", "reindex")
            assert call("daemon", "usage") == usage
            for owner, original in audited.items():
                assert accounting(*owner) == original, owner
    finally:
        try:
            for iid in active:
                if call("iteration", "get", iid)["status"] == "running":
                    call("iteration", "cancel", iid)
                    wait(iid)
        finally:
            call("daemon", "stop")


for invalid_id in ([], True):
    ping = dict(jsonrpc="2.0", method="ping", id=invalid_id)
    reply = json.loads(subprocess.check_output(
        ["store/images/example-mcp/mcp/example/server", "--prefix", "tariboy"],
        input=json.dumps(ping) + "\n", text=True, timeout=5))
    assert reply["id"] is None and reply["error"]["code"] == -32600, reply

with tempfile.TemporaryDirectory(dir="/tmp") as tmp, http.server.ThreadingHTTPServer(
        ("127.0.0.1", 0), Provider) as server:
    server.requests = queue.Queue()
    server.calls = []
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        exercise(Path(tmp), server)
    finally:
        server.shutdown()
