#!/usr/bin/env bash
# Launch only freshly built binaries with a private home and Unix socket.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d /tmp/tb-images.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export GOWORK=off
mkdir "$tmp/bin"
go build -o "$tmp/bin/" ./cmd/...
go build -C tbox -o "$tmp/bin/tbox" ./cmd/tbox

cd "$tmp"
mkdir -p sample/skills/hello
cat > sample/Tariboyfile.yaml <<'YAML'
schema_version: 4
skills:
  - dir: ./skills/hello
prompts:
  - file: ./role.md
YAML
echo shared-prompt > sample/role.md
printf '%s\n' --- 'name: hello' 'description: Say hello' --- shared-skill > sample/skills/hello/SKILL.md
cat > bin/claude <<'STUB'
#!/bin/sh
set -eu
if [ "$1" = --version ]; then echo '2.1.325 (Claude Code)'; exit; fi
grep -q shared-skill "$TBOX_IMAGE_DIR/skills/hello/SKILL.md"
test "$3" = --append-system-prompt-file
grep -q shared-prompt "$4"
STUB
cat > bin/stub <<'STUB'
#!/bin/sh
set -eu
grep -q shared-prompt "$1"
STUB
chmod 700 bin/claude bin/stub

python3 -I - <<'PY'
import json
from pathlib import Path
import subprocess as sp
import time
import tarfile

root = Path.cwd()
env = dict(HOME=root, PATH=f"{root}/bin:/usr/bin:/bin", TARIBOY_SHELL_ENV="1",
           TARIBOY_RUNTIME_DIR=root / "run", TARIBOY_STUB_HARNESS=root / "bin/stub")
build = ["tbox", "build", "--path", root / "sample", "--tag", "local"]


def run(*args, reject=False):
    p = sp.run(args, env=env, capture_output=True, timeout=15, text=True)
    if reject:
        assert p.returncode > 0, (args, p)
        if args[0] == "tariboy":
            assert "storage" in p.stderr and str(base) not in p.stderr, (args, p)
        else:
            assert str(base) in p.stderr, (args, p)
    else:
        assert p.returncode == 0, (args, p)
    return p.stdout


def call(*args):
    return json.loads(run("tariboy", "--json", *args))


def wait(check):
    end = time.monotonic() + 15
    while not check():
        if time.monotonic() > end:
            raise TimeoutError(check)
        time.sleep(0.05)


for order in ("tbox", "daemon", "concurrent"):
    base = env["TARIBOY_BASE_DIR"] = root / order
    run("tbox", "help")
    run("tbox", "version")
    assert not base.exists()
    if order == "tbox":
        run(*build)
    with sp.Popen(["tariboyd"], env=env) as daemon:
        try:
            if order == "concurrent":
                run(*build)
            wait(lambda: any((root / "run").glob("*/daemon.json")))
            assert call("daemon", "status")["pid"] == daemon.pid
            if order == "daemon":
                run(*build)
            assert (base / "VERSION").read_bytes() == b"2\n"
            assert not list(base.glob(".VERSION-*"))
            local = call("image", "inspect", "sample:local")
            assert local["skills"] == ["hello"], local
            remote = call("image", "build", root / "sample", "--name", "sample", "--tag", '["remote"]')
            assert remote["digest"] == local["digest"], (remote, local)
            for tag in ("local", "remote"):
                shown = run("tbox", "image", "show", "sample:" + tag)
                assert local["digest"] in shown and "hello: Say hello" in shown, shown
            run("tbox", "run", "sample:remote", "claude")
            call("agent", "create", "demo", "--image", "sample:local", "--harness", "stub", "--permission-mode", "default")
            iteration = call("iteration", "start", "demo")["id"]
            wait(lambda: call("iteration", "get", iteration)["status"] != "running")
            assert call("iteration", "get", iteration)["status"] == "completed"
        finally:
            daemon.terminate()
            daemon.wait(timeout=10)

run(*build, "--name", "team/sample")
run("tbox", "image", "export", "team/sample:local", "-o", "sample.tar")
with tarfile.open("sample.tar", "r:") as layout:
    assert {"index.json", "oci-layout"} <= set(layout.getnames())
env["TARIBOY_BASE_DIR"] = root / "offline"
run("tbox", "image", "import", "sample.tar")
assert local["digest"] in run("tbox", "image", "show", "team/sample:local")
run("tbox", "run", "team/sample:local", "claude")
run("tbox", "run", "team/sample@sha256:" + local["digest"], "claude")

outside = root / "outside"
outside.mkdir()
for bad in ("unversioned", "stale", "symlink"):
    base = env["TARIBOY_BASE_DIR"] = root / bad
    base.mkdir()
    if bad == "unversioned":
        (base / "config.yaml").write_text("{}\n")
    else:
        (base / "VERSION").write_text("1\n" if bad == "stale" else "2\n")
    if bad == "symlink":
        (base / "images").symlink_to(outside)

    def contents():
        return {p: p.read_bytes() if p.is_file() else p.lstat() for p in base.rglob("*")}

    before = contents()
    for args in (build, ["tariboyd"], ["tariboy", "daemon", "start"]):
        run(*args, reject=True)
        assert before == contents() and not list(outside.iterdir())

private = env["TBOX_HOME"] = root / ".tbox"
run(*build)
assert (private / "VERSION").read_bytes() == b"2\n"
assert "sample:local" in run("tbox", "image", "show", "sample:local")
assert before == contents() and not list(outside.iterdir())

del env["TBOX_HOME"], env["TARIBOY_BASE_DIR"]
assert "sample" not in run("tbox", "images")
assert (root / ".tariboy-next/VERSION").read_bytes() == b"2\n"
assert not (root / ".tariboy-next/images").exists()
PY
