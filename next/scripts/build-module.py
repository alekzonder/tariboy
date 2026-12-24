"""List safe Make goals or build a single local module package."""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys


def sources():
    if Path("modules").is_symlink():
        sys.exit("refusing symlinked modules directory")
    for path in Path("modules").glob("*/module.json"):
        name = path.parent.name
        if (re.fullmatch(r"[a-z][a-z0-9_-]{0,62}", name)
                and name not in {"rpc", "core", "daemon", "build-module"}
                and not path.parent.is_symlink() and not path.is_symlink()):
            yield name, path


def check_tree(root):
    if root.is_symlink() or not root.is_dir():
        sys.exit(f"invalid asset directory: {root}")
    for path in root.iterdir():
        if path.is_symlink() or "\\" in path.name or not (path.is_dir() or path.is_file()):
            sys.exit(f"invalid asset: {path}")
        if path.is_dir():
            check_tree(path)


modules = dict(sources())
if len(sys.argv) == 1:
    print(*modules)
    sys.exit()

name, bindir = sys.argv[1:]
manifest = modules[name]
data = json.loads(manifest.read_text())
binary = data.get("binary", "")
if data["name"] != name:
    sys.exit("invalid module name")
if binary:
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", binary) or binary.lower() == "module.json":
        sys.exit("invalid module binary")
elif not data.get("assets") or any(data.get(k) for k in (
        "programs", "services", "events", "commands", "tools", "permissions", "caller_context", "apis")):
    sys.exit("expected assets only without a module binary")

commands = {binary: "."} if binary else {}
for program in data.get("programs", []):
    client = program["name"]
    src = manifest.parent / "cmd" / client
    if (not re.fullmatch(r"[a-z][a-z0-9_-]{0,62}", client)
            or client in commands or client == binary.lower()
            or src.parent.is_symlink() or src.is_symlink()):
        sys.exit("invalid module program")
    commands[client] = f"./cmd/{client}"

dest = Path(bindir).absolute() / "modules" / name
if dest.is_symlink() or dest.parent.is_symlink() or dest.parent.parent.is_symlink():
    sys.exit("refusing symlinked module output")
dest.mkdir(parents=True, exist_ok=True)
assets = data.get("assets", {})
ui = manifest.parent / "ui"
if ui.is_symlink():
    sys.exit("refusing symlinked UI source")
build_ui = (ui / "package.json").is_file()
if build_ui and "ui" not in assets:
    sys.exit("declare assets/ui in module.json")
sources_by_kind = {}
for kind, directory in assets.items():
    if not re.fullmatch(r"[a-z][a-z0-9_-]{0,62}", kind) or directory != "assets/" + kind:
        sys.exit("invalid asset declaration")
    src = manifest.parent / directory
    if name == "ui" and kind == "web":
        src = Path("ui/out")
    if kind == "ui" and build_ui:
        src = ui / "dist"
    if src.parent.is_symlink() or src.is_symlink():
        sys.exit("refusing symlinked asset source")
    sources_by_kind[kind] = src

for path in dest.iterdir():
    if path.name == "assets" and assets:
        check_tree(path)
        if any(not p.is_dir() or p.name not in assets for p in path.iterdir()):
            sys.exit("unexpected module asset directory")
        continue
    if path.name not in {*commands, manifest.name} or path.is_symlink() or not path.is_file():
        sys.exit(f"unexpected file in module output: {path}")
if name == "ui":
    if Path("ui/out").exists():
        check_tree(Path("ui/out"))
    subprocess.run(["make", "ui-build"], check=True)
    if not Path("ui/out/index.html").is_file():
        sys.exit("missing UI export")
if build_ui:
    src = ui / "dist"
    declaration = ui / "manifest.json"
    if declaration.is_symlink() or (ui / "package.json").is_symlink():
        sys.exit("refusing symlinked UI metadata")
    metadata = json.loads(declaration.read_text())
    if metadata["id"] != name or metadata["version"] != data["version"]:
        sys.exit("UI identity differs from module.json")
    if src.exists():
        check_tree(src)
    subprocess.run(["make", "npm-deps"], check=True)
    subprocess.run(["npm", "run", "build", "-w", "./" + str(ui)], check=True)
    check_tree(src)
    shutil.copyfile(declaration, src / "manifest.json")
for src in sources_by_kind.values():
    check_tree(src)
for output, source in commands.items():
    subprocess.run([os.environ.get("GO", "go"), "build", "-trimpath", "-o", dest / output, source],
                   cwd=manifest.parent, check=True, env=dict(os.environ, GOWORK="off"))
shutil.copyfile(manifest, dest / manifest.name)
for kind, src in sources_by_kind.items():
    target = dest / assets[kind]
    if target.exists():
        shutil.rmtree(target)
    shutil.copytree(src, target, symlinks=True)
    check_tree(target)
