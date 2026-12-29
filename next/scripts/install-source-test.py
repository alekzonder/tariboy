"""Exercise a same-version source deployment on a private managed installation."""
import json
import os
import runpy
import sys
from pathlib import Path
import shutil
import subprocess as sp
import tempfile

if sys.platform != "linux":
    sys.exit(0)

src = Path.cwd()
with tempfile.TemporaryDirectory(prefix="tb-install-", dir="/tmp") as tmp:
    home = Path(tmp)
    env = dict(HOME=tmp, PATH="/usr/bin:/bin", TARIBOY_BASE_DIR=home/"data",
               TARIBOY_RUNTIME_DIR=home/"run", TARIBOY_SHELL_ENV="1")
    cli = home/".local/bin/tariboy"
    root = home/".local/lib/tariboy"

    def run(*args):
        return json.loads(sp.check_output([cli, "--json", *args], env=env, cwd=home))

    if not (src/"bin/modules/tasks").exists():
        sp.run(["make", "build-module", "tasks"], check=True)
    revision = "a"*40
    build = home/"build"
    pkg = "github.com/alekzonder/tariboy/next/internal/version"
    sp.run(["go", "build", "-ldflags", f"-X {pkg}.channel=source -X {pkg}.revision={revision}",
            "-o", str(build)+"/", "./cmd/tariboy", "./cmd/tariboyd"], check=True)
    for name in ("tariboy-mail", "tariboy-shim", "modules"):
        (build/name).symlink_to(src/"bin"/name)
    os.environ.clear()
    os.environ.update({k: str(v) for k, v in env.items()})
    installer = runpy.run_path("scripts/install-source.py")

    def deploy():
        installer["install"](build, revision)

    version = (src/"scripts/release-version.txt").read_text().strip()
    cli.parent.mkdir(parents=True)
    (root/version).mkdir(parents=True)
    (root/"current").symlink_to(version)
    for name in installer["PROGRAMS"]:
        shutil.copy2(src/"bin"/name, root/version/name)
        (cli.parent/name).symlink_to(root/"current"/name)
    with (root/version/"tariboy-mail").open("ab") as f:
        f.write(b"old build")
    (root/"next-install.json").write_text(json.dumps(dict(
        History=[version], Checks={version:installer["digest"](root/version)}, Pending=None)))
    module = src/"bin/modules/tasks"
    try:
        initial = run("daemon", "start")
        permissions = json.loads((module/"module.json").read_text())["permissions"]
        run("module", "install", module, "--approved", json.dumps(permissions))
        run("module", "enable", "tasks")
        run("module", "link", module, "ttasks")
        changed = home/"changed/modules/tasks"
        changed.mkdir(parents=True)
        (changed/"module.json").write_text(json.dumps({"name": "tasks", "permissions": {}}))
        try:
            list(installer["plans"](home/"changed", installer["modules"]()))
            raise AssertionError("changed permissions accepted")
        except SystemExit as exc:
            assert "permissions changed" in str(exc)
        marker = home/"data/modules/tasks/data/keep"
        marker.write_text("kept")
        deploy()
        assert run("daemon", "status")["pid"] != initial["pid"]
        assert run("module", "inspect", "tasks")["running"]
        assert (cli.parent/"ttasks").resolve().is_file()
        assert marker.read_text() == "kept"
        assert installer["up_to_date"](revision)
        assert not installer["up_to_date"]("b"*40)
        os.environ["FORCE"] = "1"
        assert not installer["up_to_date"](revision)
        del os.environ["FORCE"]
        assert run("version")["revision"] == revision
        assert run("daemon", "status")["build"]["revision"] == revision
        assert (root/"current").readlink() == Path(version+"+g"+revision)
        assert (root/version/"tariboy-mail").read_bytes().endswith(b"old build")
        run("rollback")
        assert (root/"current").readlink() == Path(version)
        run("rollback")
        assert run("version")["revision"] == revision
        run("update", version)
        before = run("daemon", "status")
        with (root/version/"tariboy-mail").open("ab") as f:
            f.write(b"unverified")
        try:
            deploy()
            raise AssertionError("unverified installation accepted")
        except SystemExit as exc:
            assert "Installed payload changed" in str(exc)
        assert run("daemon", "status") == before
    finally:
        run("daemon", "stop")
