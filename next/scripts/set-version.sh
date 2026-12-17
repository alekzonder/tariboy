#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
python3 - "$@" <<'PY'
from pathlib import Path
import re
import sys

pins = {}
for name in ("internal/version/version.go", "tbox/internal/version/version.go",
             "scripts/release-version.txt", "README.md", "docs/docs/quickstart.mdx",
             "docs/docs/security-controls.mdx", "docs/docs/support.mdx"):
    path = Path(name)
    pins[path] = path.read_text()
old = re.search(r'^const Version = "([0-9.]+)"$', pins[Path("internal/version/version.go")], re.M)[1]
if len(sys.argv) != 2:
    sys.exit("usage: scripts/set-version.sh X.Y.Z | --check")
new = old if sys.argv[1] == "--check" else sys.argv[1]
if not re.fullmatch(r"(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}", new):
    sys.exit("usage: scripts/set-version.sh X.Y.Z")
parts = tuple(map(int, new.split(".")))
if parts < (0, 900, 0) or max(parts) >= 2**64:
    sys.exit("unsupported next release version")
for path, text in pins.items():
    pin = {".go": f'const Version = "{old}"', ".txt": old}.get(path.suffix, f"`{old}`")
    if text.count(pin) != 1 or text.count(old) != 1 or (path.suffix == ".txt" and text.strip() != old):
        sys.exit(f"expected a single {old} pin in {path}")
if new != old:
    for path, text in pins.items():
        path.write_text(text.replace(old, new))
PY
