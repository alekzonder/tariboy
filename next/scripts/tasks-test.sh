#!/usr/bin/env bash
# Run only disposable, locally built programs, with no operator credentials.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d /tmp/tb-tasks.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export GOWORK=off
make build-core BINDIR="$tmp/bin"
make build-module tasks BINDIR="$tmp/bin"
go build -C scripts/testdata/sdk-consumer -o "$tmp/bin/sdk-consumer" .
images=$PWD/store/images
cd "$tmp"
printf 'mail:\n  max_message_size: 4KiB\n  max_result_size: 5KiB\n' > external.yaml
cat > stub <<'STUB'
#!/usr/bin/python3
import json
import os
from pathlib import Path
import subprocess as sp
import time

home = Path.home()
def call(*args):
    return json.loads(sp.check_output([args[0], "--json", *args[1:]], timeout=10))

for letter in call("tmail", "current"):
    assert letter["from"] == "module:tasks"
    hidden = sp.run(["ttasks", "show", "DEV-1", "--json"], capture_output=True)
    assert hidden.returncode and json.loads(hidden.stderr)["error"]["code"] == "tasks.not_found"
    assert sp.call(["ttool", "tasks.comment", '{"key":"DEV-2","text":"fake","author":"customer"}']) != 0
    if os.environ["TARIBOY_AGENT"] == "alice":
        key = call("ttasks", "goal")["key"]
        if key == "DEV-2":
            assert [task["key"] for task in call("ttasks", "list")] == [key]
            call("ttasks", "update", key, "--status", "in_progress")
            (home / "started").touch()
            until = time.monotonic() + 30
            while not (home / "resume").exists():
                assert time.monotonic() < until
                time.sleep(.05)
            assert call("ttasks", "goal")["key"] == key
            call("ttasks", "update", key, "--status", "waiting")
            call("ttasks", "comment", key, "@bob @agent:bob check " + "ж"*3000)
        else:
            assert key == "DEV-3"
            call("ttasks", "done", key)
    else:
        assert "check" in letter["text"] and letter["text"].endswith("...")
        assert call("ttasks", "show", "DEV-2")["level"] == "comment"
        assert call("ttasks", "comments", "DEV-2")[0]["author"] == "alice"
        assert sp.call(["ttasks", "done", "DEV-2"]) != 0
        call("ttasks", "comment", "DEV-2", "@customer reviewed")
    call("tmail", "ack", str(letter["id"]))
STUB
chmod 700 stub

python3 -I - "$images" <<'PY'
import json
from pathlib import Path
import subprocess as sp
import sys
import time

images = Path(sys.argv[1])
root = Path.cwd()
pkg = root / "bin/modules/tasks"
env = dict(HOME=root, PATH=f"{root}/bin:{root}/.local/bin:/usr/bin:/bin",
           TARIBOY_SHELL_ENV="1", TARIBOY_CONFIG=root / "external.yaml",
           TARIBOY_STUB_HARNESS=root / "stub", TARIBOY_BASE_DIR=root / "base",
           TARIBOY_RUNTIME_DIR=root / "run")

def run(*args, client="tariboy", ok=True):
    p = sp.run([client, "--json", *args], env=env, capture_output=True, timeout=20)
    assert (p.returncode == 0) == ok, (client, args, p.stdout, p.stderr)
    if ok and p.stdout:
        return json.loads(p.stdout)
    if not ok:
        assert not p.stdout, p.stdout
        return json.loads(p.stderr)["error"]

def task(*args, **kw):
    return run(*args, client="ttasks", **kw)

def wait(check):
    end = time.monotonic() + 30
    while not check():
        if time.monotonic() > end:
            for name in ("alice", "bob"):
                for it in run("iteration", "list", name):
                    print(it["status"], run("iteration", "logs", it["id"]))
            raise TimeoutError(check)
        time.sleep(.1)

run("daemon", "start")
try:
    permissions = json.loads((pkg / "module.json").read_text())["permissions"]
    run("module", "install", pkg, "--approved", json.dumps(permissions))
    run("module", "enable", "tasks")
    run("module", "link", pkg, "ttasks")
    for image, skills in (("basic", ["mail"]), ("basic-with-tasks", ["mail", "tasks"])):
        run("image", "build", images / image, "-t", image)
        built = run("image", "inspect", image)
        assert built["skills"] == skills
        if image == "basic":
            assert built["capabilities"] == ["mail"]
    for name in ("alice", "bob"):
        run("agent", "create", name, "--image", "basic-with-tasks", "--harness", "stub", "--permission-mode", "default")
        run("agent", "start", name)
    assert task("queue-create", "DEV")["reply_mode"] == "semi"
    socket, = (root / "run").glob("*/rpc.sock")
    sp.run(["sdk-consumer", socket, "enabled"], env=env, check=True, timeout=20)
    assert task("create", "DEV-2", "что ты умеешь?", "--assignee", "tasker", ok=False)["code"] == "tasks.invalid_input"
    assert task("create", "DEV", "test", "--assignee", "missing", ok=False)["code"] == "tasks.unknown_agent"
    assert task("done", "DEV-99", ok=False)["code"] == "tasks.not_found"
    missing = sp.run(["ttasks", "done", "DEV-99"], env=env, capture_output=True, timeout=20)
    assert missing.returncode and b"Task not found" in missing.stderr and b"Hint:" in missing.stderr, missing
    task("create", "DEV", "hidden")
    initial = task("create", "DEV", "initial", "--importance", "2")
    assigned = task("assign", "DEV-2", "alice")
    assert assigned["assignee"] == "alice"
    wait(Path("started").exists)
    task("create", "DEV", "urgent", "--assignee", "alice", "--importance", "1")
    assert [t["key"] for t in task("list", "--assignee", "alice")] == ["DEV-3", "DEV-2"]
    run("module", "restart", "tasks")
    Path("resume").touch()
    wait(lambda: task("show", "DEV-3")["status"] == "done")
    wait(lambda: any("reviewed" in m["text"] for m in run("mail", "list")))
    assert [c["author"] for c in task("comments", "DEV-2")] == ["alice", "bob"]
    assert task("show", "DEV-2")["status"] == "waiting"
    for name, count in (("alice", 2), ("bob", 1)):
        wait(lambda: all(i["status"] != "running" for i in run("iteration", "list", name)))
        history = run("iteration", "list", name)
        assert [i["status"] for i in history] == ["completed"] * count, history
    pending, = task("list", "--status", "waiting", "--waiting-for", "customer")
    assert pending["key"] == "DEV-2" and pending["waiting_for"] == ["customer"]
    assert task("list", "--waiting-for", "bob") == []
    task("comment", "DEV-2", "Thanks for reviewing")
    paused = task("show", "DEV-2")
    assert paused["waiting_for"] == [] and paused["status"] == "waiting"
    task("access", "DEV-2", "remove", "bob")
    assert task("update", "DEV-2", "--status", "open", "--expected-version", str(initial["version"]), ok=False)["code"] == "tasks.conflict"
    assert task("show", "DEV-2")["status"] == "waiting"
    assert task("update", "DEV-2", "--title", "reviewed")["title"] == "reviewed"
    moved = task("move", "DEV-1", "DEV-2")
    assert moved["parent"] == "DEV-2"
    assert task("done", "DEV-1", "--expected-version", str(moved["version"]))["status"] == "done"
    assert task("queue-mode", "DEV", "automatic")["reply_mode"] == "automatic"
    run("agent", "stop", "bob")
    ticket = task("create", "DEV", "Confirm timeout")
    mention = task("comment", ticket["key"], "@bob check timeout")
    paused = task("show", ticket["key"])
    assert paused["status"] == "waiting" and paused["reply_requests"][0]["comment_id"] == mention["id"]
    resumed = task("dismiss", ticket["key"], "bob", "--expected-version", str(paused["version"]))
    assert resumed["status"] == "open" and resumed["waiting_for"] == []
    run("module", "disable", "tasks")
    task("list", ok=False)
    sp.run(["sdk-consumer", socket, "disabled"], env=env, check=True, timeout=20)
    run("module", "enable", "tasks")
    assert len(task("list")) == 4
    run("module", "unlink", "ttasks")
except Exception:
    print(run("module", "logs", "tasks"))
    raise
finally:
    run("daemon", "stop")
print("isolated task CLI, agent ACL, two goals and mention delivery passed")
PY
