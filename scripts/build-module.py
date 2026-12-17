"""List safe Make goals or build a single local example package."""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys


def sources():
    for path in Path("examples/modules").glob("*/module.json"):
        name = path.parent.name
        if (re.fullmatch(r"[a-z][a-z0-9_-]{0,62}", name)
                and name not in {"rpc", "core", "daemon", "build-module"}
                and not path.parent.is_symlink() and not path.is_symlink()):
            yield name, path


modules = dict(sources())
if len(sys.argv) == 1:
    print(*modules)
    sys.exit()

name, bindir = sys.argv[1:]
manifest = modules[name]
data = json.loads(manifest.read_text())
binary = data["binary"]
if (data["name"] != name or not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", binary)
        or binary.lower() == "module.json"):
    sys.exit("invalid module name or binary")

dest = Path(bindir).absolute() / "modules" / name
if dest.is_symlink() or dest.parent.is_symlink():
    sys.exit("refusing symlinked module output")
dest.mkdir(parents=True, exist_ok=True)
for path in dest.iterdir():
    if path.name not in {binary, manifest.name} or path.is_symlink() or not path.is_file():
        sys.exit(f"unexpected file in module output: {path}")
subprocess.run([os.environ.get("GO", "go"), "build", "-trimpath", "-o", dest / binary, "."],
               cwd=manifest.parent, check=True, env=dict(os.environ, GOWORK="off"))
shutil.copyfile(manifest, dest / manifest.name)
