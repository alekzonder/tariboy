"""Check the staged removal of old extension names in the working tree."""
from __future__ import annotations

from collections import Counter
import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
TABLE = "scripts/testdata/module-names.tsv"
HEADER = "path\tkind\tidentifier\tcount\towner\tstage\tline_hashes"
STEM = re.compile("plugin|плагин", re.I)
TOKEN = re.compile(r"[\w-]+")
SELF = {"scripts/module_names.py", "scripts/module_names_test.py"}


def tokens(line):
    if STEM.search(line):
        for token in TOKEN.findall(line):
            if STEM.search(token):
                yield token


def scan(path: str, data: bytes) -> list[tuple[str, str]]:
    hits = [("path", token) for token in tokens(path)]
    if b"\0" not in data:
        text = data.decode("utf-8", "replace")
        if STEM.search(text):
            for i, line in enumerate(text.splitlines(), 1):
                hits.extend((str(i), token) for token in tokens(line))
    return hits


def read_file(path):
    file = ROOT / path
    if any((ROOT / parent).is_symlink() for parent in reversed(Path(path).parents)):
        raise ValueError(f"{path}: symlinked directory")
    if file.is_symlink():
        if path == TABLE:
            raise ValueError(f"{path}: symlinked budget")
        return b""
    return file.read_bytes()


def inventory():
    files = subprocess.check_output(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"], cwd=ROOT
    )
    for path in sorted(set(map(os.fsdecode, files.split(b"\0"))) - {"", TABLE}):
        data = read_file(path)
        matches = scan(path, data)
        if not matches:
            continue
        lines = data.decode("utf-8", "replace").splitlines()
        for location, token in matches:
            kind, digest = "path", "-"
            if location != "path":
                line = lines[int(location) - 1].strip()
                kind, digest = "text", hashlib.sha256(line.encode()).hexdigest()[:16]
            yield (path, kind, token, digest), location


def read_budget():
    lines = read_file(TABLE).decode().splitlines()
    if not lines or lines[0] != HEADER:
        raise ValueError(f"{TABLE}: invalid header")
    budget = Counter()
    owners = {}
    for number, line in enumerate(lines[1:], 2):
        error = f"{TABLE}:{number}: invalid row"
        fields = line.split("\t")
        if len(fields) != 7:
            raise ValueError(error)
        path, kind, token, count, owner, stage, hashes = fields
        if not (path and path != TABLE and TOKEN.fullmatch(token) and STEM.search(token)):
            raise ValueError(error)
        if path in SELF:
            valid = owner == "scanner" and stage == "-"
        elif owner.startswith("external:"):
            valid = re.fullmatch("external:[a-z0-9-]+", owner) and stage == "-" and kind == "text"
        else:
            valid = re.fullmatch("[a-z][a-z0-9-]*", owner) and re.fullmatch("[2-9]|10", stage)
        digests = hashes.split(",")
        if not valid or count != str(len(digests)) or digests != sorted(digests):
            raise ValueError(error)
        for digest, amount in Counter(digests).items():
            key = path, kind, token, digest
            if key in budget or not (
                (kind == "path" and digest == "-") or
                (kind == "text" and re.fullmatch("[0-9a-f]{16}", digest))
            ):
                raise ValueError(error)
            owners[key] = owner, stage
            budget[key] = amount
    return budget, owners


def main(argv: list[str]) -> int:
    if argv not in (["--report"], ["--check"], ["--final"]):
        print("usage: module_names.py --report | --check | --final", file=sys.stderr)
        return 2
    mode = argv[0]
    violations = 0
    try:
        remaining, owners = read_budget()
        for key, location in inventory():
            path, kind, token, digest = key
            owner, stage = owners.get(key, ("unassigned", "?"))
            if mode == "--report":
                print(f"{path}:{location}", token, owner, stage, digest, sep="\t")
            elif remaining[key] <= 0 or (mode == "--final" and stage != "-"):
                if violations < 20 or mode == "--check":
                    print(f"{path}:{location}: unexpected {token} ({owner}, {digest})", file=sys.stderr)
                violations += 1
            remaining[key] -= 1
        if mode == "--check":
            for (path, kind, token, digest), count in (+remaining).items():
                print(f"{path}: stale {kind} {token} x{count} ({digest})", file=sys.stderr)
                violations += 1
    except (OSError, subprocess.CalledProcessError, ValueError) as error:
        print(error, file=sys.stderr)
        return 2
    if mode == "--final" and violations:
        print(f"{violations} unexpected names. Use --report for the inventory.", file=sys.stderr)
    return int(violations > 0)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
