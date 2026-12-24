"""Install once across concurrent Make processes in this worktree."""
import fcntl
from pathlib import Path
import subprocess
import sys

with Path("package-lock.json").open() as lock:
    fcntl.flock(lock, fcntl.LOCK_EX)
    installed = Path("node_modules/.package-lock.json")
    if not installed.exists() or any(
        Path(manifest).stat().st_mtime_ns > installed.stat().st_mtime_ns
        for manifest in sys.argv[1:]
    ):
        subprocess.run(["npm", "ci", "--no-fund", "--no-audit"], check=True)
