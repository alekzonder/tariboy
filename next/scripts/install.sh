#!/usr/bin/env bash
# Run the downloaded file with bash install.sh X.Y.Z.
set -euo pipefail
exec python3 - "$0" "$@" <<'PY'
import gzip
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import subprocess
import sys
import tarfile
import tempfile

if len(sys.argv) != 3 or not re.fullmatch(r"(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}", sys.argv[2]):
    sys.exit("usage: bash install.sh X.Y.Z")
version = sys.argv[2]
parts = tuple(map(int, version.split(".")))
if parts < (0, 900, 0) or max(parts) >= 2**64:
    sys.exit("unsupported next release version")
if platform.system() != "Linux" or platform.machine() not in ("x86_64", "aarch64"):
    sys.exit("requires Linux x86_64 or aarch64")
home = Path(os.environ["HOME"])
root = home / ".local/lib/tariboy"
programs = {"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"}
if (root / "current").is_symlink():
    sys.exit("existing installation, use tariboy update")
for path in [root, *(home / ".local/bin" / name for name in programs)]:
    if os.path.lexists(path):
        sys.exit(f"refusing to replace {path}")

tag = "next-v" + version
base = "https://github.com/alekzonder/tariboy/releases/download/" + tag
target = "linux-" + platform.machine()
archives = {p: f"tariboy_{version}_{p}.tar.gz" for p in ("linux-x86_64", "linux-aarch64")}
archive = archives[target]


def fetch(name, limit):
    cmd = ["curl", "-q", "-fsSL", "--proto", "=https", "--proto-redir", "=https",
           "--max-time", "180", "--max-filesize", str(limit), f"{base}/{name}"]
    with subprocess.Popen(cmd, stdout=subprocess.PIPE) as proc:
        data = proc.stdout.read(limit + 1)
        if len(data) > limit:
            proc.kill()
            sys.exit(f"{name} exceeds size limit")
        if proc.wait():
            sys.exit(f"download failed for {name}")
    return data


def verify(name, data):
    if hashlib.sha256(data).hexdigest() != hashes[name]:
        sys.exit(f"checksum mismatch for {name}")


sums = fetch("SHA256SUMS", 65536)
lines = sums.decode("ascii").splitlines()
hashes = {line[66:]: line[:64] for line in lines if re.fullmatch("[0-9a-f]{64}  .+", line)}
if len(lines) != 4 or hashes.keys() != {"install.sh", "release.json", *archives.values()}:
    sys.exit("invalid SHA256SUMS")
verify("install.sh", Path(sys.argv[1]).read_bytes())
manifest = fetch("release.json", 65536)
verify("release.json", manifest)
info = json.loads(manifest)
if (type(info["format"]) != int or info["channel"] != "next" or info["tag"] != tag or info["version"] != version
        or info["format"] != 1 or not re.fullmatch("[a-f0-9]{40}", info["commit"])
        or info["archives"].keys() != archives.keys()):
    sys.exit("unexpected release metadata")
for key, name in archives.items():
    entry = info["archives"][key]
    if entry["name"] != name or type(entry["size"]) != int or not 0 < entry["size"] <= 128 << 20:
        sys.exit("invalid archive metadata")
size = info["archives"][target]["size"]
data = fetch(archive, size)
verify(archive, data)
if len(data) != size:
    sys.exit("archive size mismatch")

with tempfile.TemporaryDirectory() as directory:
    path = Path(directory)
    (path / "SHA256SUMS").write_bytes(sums)
    (path / "release.json").write_bytes(manifest)
    (path / archive).write_bytes(data)
    del data
    cli = path / "tariboy"
    with gzip.open(path / archive) as stream:
        # The publisher emits four plain tar headers. Never extract paths from the archive.
        while programs:
            member = tarfile.TarInfo.frombuf(stream.read(512), "ascii", "strict")
            if (member.name not in programs or member.type != tarfile.REGTYPE
                    or not member.mode & 0o111 or not 0 < member.size <= 128 << 20):
                sys.exit("invalid archive member")
            programs.remove(member.name)
            content = stream.read(member.size)
            if len(content) != member.size:
                sys.exit("short archive")
            if member.name == "tariboy":
                cli.write_bytes(content)
            stream.read(-member.size % 512)
        end = stream.read(65537)
        if not 1024 <= len(end) <= 65536 or any(end):
            sys.exit("unexpected trailing archive data")
    cli.chmod(0o700)
    sys.exit(subprocess.call([cli, "_install", version, directory]))
PY
