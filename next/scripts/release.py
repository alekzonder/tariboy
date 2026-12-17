"""Assemble the five assets from two native archives."""
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys

tag, commit, directory = sys.argv[1:]
out = Path(directory)
version = Path("scripts/release-version.txt").read_text().strip()
if tag != "next-v" + version:
    sys.exit(f"expected next-v{version}, got {tag}")
subprocess.run(["bash", "scripts/set-version.sh", "--check"], check=True)
if not re.fullmatch("[0-9a-f]{40}", commit):
    sys.exit("invalid release commit")
archives = {}
for platform in ("linux-x86_64", "linux-aarch64"):
    name = f"tariboy_{version}_{platform}.tar.gz"
    size = (out / name).stat().st_size
    if not 0 < size <= 128 << 20:
        sys.exit(f"invalid size of {name}")
    archives[platform] = dict(name=name, size=size)
manifest = dict(channel="next", version=version, tag=tag, commit=commit, format=1, archives=archives)
(out / "release.json").write_text(json.dumps(manifest, indent=2) + "\n")
shutil.copy("scripts/install.sh", out)
names = ["install.sh", "release.json", *(item["name"] for item in archives.values())]
(out / "SHA256SUMS").write_text("".join(
    f"{hashlib.sha256((out / name).read_bytes()).hexdigest()}  {name}\n" for name in names))
if sorted(p.name for p in out.iterdir()) != sorted(names + ["SHA256SUMS"]):
    sys.exit("unexpected release assets")
