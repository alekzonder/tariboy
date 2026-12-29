"""Refresh a running, managed Linux installation from a trusted Next build."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess as sp
import tempfile

PROGRAMS = ("tariboy", "tariboyd", "tariboy-mail", "tariboy-shim")
LOCAL = Path.home()/".local"
ROOT = LOCAL/"lib/tariboy"
CLI = LOCAL/"bin/tariboy"
STATE = ROOT/"next-install.json"
RECEIPT = ROOT/"source-installed.json"


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def call(*args):
    return json.loads(sp.check_output([CLI, "--json", *args]))


def digest(directory):
    # Same framing as internal/install/state.go, also checked by tariboy update.
    h = hashlib.sha256()
    for name in PROGRAMS:
        path = directory/name
        require(not path.is_symlink() and path.is_file() and os.access(path, os.X_OK), path)
        h.update(f"{name} {path.stat().st_size}\n".encode())
        with path.open("rb") as f:
            while chunk := f.read(1024 * 1024):
                h.update(chunk)
    return h.hexdigest()


def modules():
    require(not os.environ.get("TARIBOY_CONTEXT") and not os.environ.get("TARIBOY_RPC_URL"),
            "Unset TARIBOY_CONTEXT and TARIBOY_RPC_URL before installing locally")
    return {m["manifest"]["name"]: m for m in call("module", "list") or []}


def plans(build, installed):
    for name, old in installed.items():
        package = build/"modules"/name
        if not package.exists():
            continue
        manifest = json.loads((package/"module.json").read_text())
        require(manifest["name"] == name, f"Unexpected package for {name}")
        approved = old["manifest"].get("permissions", {})
        require(manifest.get("permissions", {}) == approved,
                f"{name} permissions changed. Review and approve the module manually.")
        yield name, package, json.dumps(approved)


def enable_package(name, package, approved, enabled):
    call("module", "install", package, "--approved", approved)
    if enabled:
        call("module", "enable", name)


def refresh(plan, installed, backup):
    for name, package, approved in plan:
        old = installed[name]
        print(f"Updating {name}", flush=True)
        call("module", "uninstall", name)
        try:
            enable_package(name, package, approved, old["enabled"])
            state = call("module", "inspect", name)
            if state["enabled"] != old["enabled"] or old["running"] and not state["running"]:
                raise RuntimeError(f"Check module status for {name}")
        except Exception:
            original = backup/"packages"/name
            shutil.copytree(backup/"base/modules"/name/"package", original)
            (original/"module.json").write_text(json.dumps(old["manifest"]))
            if name in modules():
                call("module", "uninstall", name)
            enable_package(name, original, approved, old["enabled"])
            raise
        for program in old["manifest"].get("programs", []):
            client = program["name"]
            link = LOCAL/"bin"/client
            if link.is_symlink() and link.resolve().parent == LOCAL/"share/tariboy-next/programs"/name:
                call("module", "link", package, client)


def current():
    require(not ROOT.is_symlink() and not STATE.is_symlink() and STATE.is_file(), "Invalid installation")
    state = json.loads(STATE.read_bytes())
    version = state["History"][0]
    require(not state["Pending"] and re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:\+g[a-f0-9]{40})?", version)
            and (ROOT/"current").readlink() == Path(version), "Invalid installation or unfinished update")
    require(not (ROOT/version).is_symlink() and {p.name for p in (ROOT/version).iterdir()} == set(PROGRAMS),
            "Unexpected installation directory")
    require(digest(ROOT/version) == state["Checks"][version], "Installed payload changed")
    for name in PROGRAMS:
        require((LOCAL/"bin"/name).readlink() == ROOT/"current"/name, f"Foreign link for {name}")
    status = call("daemon", "status")
    require(status["status"] == "running" and Path(f'/proc/{status["pid"]}/exe').resolve() == ROOT/version/"tariboyd",
            "Expected the running daemon from this installation")
    return version, status


def install(build, revision):
    os.umask(0o077)
    version, status = current()
    info = json.loads(sp.check_output([build/"tariboy", "--json", "version"]))
    require(info.get("channel") == "source" and info["revision"] == revision and not info["dirty"],
            "Expected a clean source build of the requested commit")
    target_id = info["version"] + "+g" + revision
    expected = f'{info["version"]} (source {revision[:8]})'
    require(sp.check_output([build/"tariboyd", "--version"], text=True).strip() == expected,
            "Daemon build does not match the CLI")
    print("Current:", version, "Target:", target_id, flush=True)
    proc = Path("/proc")/str(status["pid"])
    require(len((proc/"cmdline").read_bytes().rstrip(b"\0").split(b"\0")) == 1,
            "Daemon has explicit launch arguments. Use the original launch command.")
    # Keep the daemon's launch environment, including opt-in settings grants.
    env = dict(item.split(b"=", 1) for item in (proc/"environ").read_bytes().split(b"\0") if item)
    cwd = (proc/"cwd").resolve(strict=True)
    paths = call("paths")
    base = Path(paths["base_dir"])
    require(base.is_dir() and not base.is_symlink() and not ROOT.parent.resolve().is_relative_to(base.resolve()),
            "Invalid base")
    require(Path(paths["pid_file"]).is_file() and
            json.loads(Path(paths["pid_file"]).read_text())["instance"] == status["instance"],
            "Daemon identity changed")
    call("config", "validate")
    sp.run([build/"tariboy", "config", "validate"], env=env, cwd=cwd, check=True)
    target = json.loads(sp.check_output([build/"tariboy", "--json", "paths"], env=env, cwd=cwd))
    require(target == paths, "New build selected a different installation")
    installed = modules()
    plan = list(plans(build, installed))
    require(all(op.get("finished") for op in call("operation", "list") or []),
            "Wait for background operations before restarting")
    backup = Path(tempfile.mkdtemp(prefix=".tariboy-backup-", dir=ROOT.parent))
    print("Private backup:", backup, flush=True)
    (backup/"source").write_text(revision + "\n")
    require(call("daemon", "status") == status, "Daemon changed. Retry the install.")
    require(shutil.disk_usage(backup).free > sum((build/name).stat().st_size for name in PROGRAMS)
            + int(sp.check_output(["du", "-sb", base]).split()[0]), "Not enough space for backup")
    staged = backup/"new"
    staged.mkdir()
    for name in PROGRAMS:
        shutil.copyfile(build/name, staged/name)
        (staged/name).chmod(0o700)
    shutil.copy2(STATE, backup/STATE.name)
    RECEIPT.unlink(missing_ok=True)
    sp.run([staged/"tariboy", "_install", "source", revision, status["instance"], backup],
           cwd=cwd, env=env, check=True)
    after = call("daemon", "status")
    require(after["status"] == "running" and after["instance"] != status["instance"]
            and after["build"]["revision"] == revision and after["build"]["channel"] == "source",
            "Daemon restart not confirmed")
    refresh(plan, installed, backup)
    require((ROOT/"current").readlink() == Path(target_id), "Active build changed")
    receipt = backup/"receipt"
    receipt.write_text(json.dumps({"build": target_id, "modules": sorted(installed)}))
    receipt.replace(RECEIPT)
    print("Running", after)


def up_to_date(revision):
    version, status = current()
    if (os.environ.get("FORCE") == "1" or not version.endswith("+g" + revision)
            or status.get("build", {}).get("revision") != revision or not RECEIPT.is_file()):
        return False
    installed = modules()
    return (json.loads(RECEIPT.read_bytes()) == {"build": version, "modules": sorted(installed)}
            and all(not item["enabled"] or item["running"] for item in installed.values()))


def main():
    sp.run(["git", "fetch", "origin", "refs/heads/main:refs/remotes/origin/main"], check=True)
    revision = sp.check_output(["git", "rev-parse", "--verify", "origin/main^{commit}"], text=True).strip()
    if up_to_date(revision):
        print("Already installed:", revision)
        return
    print("Building origin/main", revision, flush=True)
    with tempfile.TemporaryDirectory(prefix="tb-build-") as tmp:
        tree = Path(tmp)/"source"
        sp.run(["git", "worktree", "add", "--detach", tree, revision], check=True)
        try:
            source = tree/"next"
            available = sp.check_output(["python3", "scripts/build-module.py"], cwd=source, text=True).split()
            sp.run(["make", "build-core", "BUILD_CHANNEL=source"], cwd=source, check=True)
            for name in sorted(modules().keys() & set(available)):
                sp.run(["make", "build-module", name], cwd=source, check=True)
            install(source/"bin", revision)
        finally:
            sp.run(["git", "worktree", "remove", tree], check=True)


if __name__ == "__main__":
    main()
