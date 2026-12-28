"""Check the autonomous build from the repository root."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys

REPO = "github.com/alekzonder/tariboy"
PROJECT = REPO + "/next"
OPERATOR = ("api/core", "sdk/go/core", "sdk/go/http")
LIBS = ("libs/resourcekit", "libs/harnesskit", "libs/operationkit", "libs/commandkit", "libs/diagnostickit", "libs/imagekit", "libs/skillkit", "libs/mailkit", "libs/rpckit", "libs/moduleproto")
PROVIDER_DIRS = {"modules/" + name for name in subprocess.check_output(
    [sys.executable, Path(__file__).with_name("build-module.py")], text=True,
).split()}
ALLOWED = {
    "core": LIBS,
    "libs/imagekit": ("libs/diagnostickit", "libs/skillkit"),
    "libs/resourcekit": ("libs/harnesskit","libs/imagekit","libs/skillkit","libs/diagnostickit"),
    "libs/skillkit": (),
    "libs/promptkit": (),
    "libs/rpckit": (),
    "libs/moduleproto": ("libs/rpckit", "libs/commandkit"),
    "libs/mailkit": ("libs/rpckit",),
    "libs/aiproxy": (),
    "libs/authkit": (),
    "libs/harnesskit": (),
    "libs/commandkit": (),
    "libs/diagnostickit": (),
    "libs/logkit": (),
    "libs/operationkit": (),
    "cmd": ("internal", *OPERATOR, *LIBS, "core", "libs/authkit", "libs/aiproxy", "libs/logkit"),
    "internal": (*OPERATOR, *LIBS, "core", "libs/authkit", "libs/aiproxy", "libs/logkit"),
    **dict.fromkeys(PROVIDER_DIRS, ("libs/commandkit", "libs/moduleproto", "libs/rpckit", "libs/mailkit")),
    "modules/library": ("libs/promptkit", "libs/commandkit", "libs/moduleproto", "libs/rpckit", "libs/resourcekit", "libs/skillkit", "libs/imagekit", "libs/harnesskit", "libs/diagnostickit"),
}

# Match wire names, table names and product fields without reserving ordinary words.
PROVIDERS = r"(?:tasks|assessments|groups|stores|scripts|scheduler|telegram|compose|epics|workflows|calendar|echo)"
TABLES = rf"(?:{PROVIDERS}|(?:tasks?|epics?|groups?|stores?|scripts?|scheduled|scheduler|telegram|compose|assessments?|workflows?|calendar|echo)_\w+)"
HARNESSES = r"(?:codex|claude|opencode|cursor|stub)"
MODE_CONTRACT = re.compile(
    r'\.(?:ExecutionMode|Mode)\s*(?:==|!=)\s*["`](?:exec|tmux|session)["`]'
    r'|\bswitch\s+[\w.]+\.ExecutionMode\s*{'
)
HARNESS_CONTRACT = re.compile(
    rf'(?<!json:)["`](?:{HARNESSES}|model_not_found)["`]|\bharnesskit\.{HARNESSES}\w*', re.I,
)
CONTRACT = re.compile(
    rf"""(?:['"`]|(?m:^[ \t]*-[ \t]+))(?:[\w-]+\.)*{PROVIDERS}[.:]|\btariboy-module-{PROVIDERS}\b"""
    rf"""|(?:\bcase\s+|(?:provider|module)(?:\.?(?:id|name))?["']?\s*[:=!(]+\s*)['"`]{PROVIDERS}['"`]"""
    rf"|\b(?:from|join|into|update|table(?:\s+if\s+not\s+exists)?)\s+[\"`\[]?{TABLES}\b"
    r"|(?:task|epic|group|workflow|assessment)_?id\b|\b(?:ttasks|tscripts)\b"
    r"|\bTARIBOY_(?:TASKS?|EPIC|GROUPS?|WORKFLOW|SCRIPTS?|TELEGRAM|SCHEDULER|ASSESSMENTS?)_",
    re.I,
)


def check_imports(root, allowed, tags=""):
    fmt = '{{if not .Standard}}{{or .ForTest .ImportPath}}\t{{.Dir}}\t{{join .Imports " "}}{{end}}'
    lines = subprocess.check_output(
        [os.getenv("GO", "go"), "list", f"-tags={tags}", "-deps", "-test", "-f", fmt, "./..."],
        text=True, cwd=root,
    )
    if not lines:
        sys.exit(f"{root}: no Go packages")
    for line in lines.splitlines():
        package, directory, imports = line.split("\t")
        if package.startswith(PROJECT + "/core/internal/") and PROJECT + "/core" in imports.split():
            sys.exit(f"{package}: forbidden dependency {PROJECT}/core")
        if package.endswith(".test"):
            package = package[:-5]
        if (package == REPO or package.startswith(REPO + "/")) and not package.startswith(PROJECT + "/"):
            sys.exit(f"{root}: forbidden dependency {package}")
        if package == PROJECT or package.startswith(PROJECT + "/"):
            path = package[len(PROJECT) + 1:]
            if not any(path == p or path.startswith(p + "/") for p in allowed):
                sys.exit(f"{root}: forbidden dependency {package}")
        local = Path(directory).resolve()
        if Path.cwd() in local.parents and not any(
            Path(p).resolve() in (local, *local.parents) for p in allowed
        ):
            sys.exit(f"{root}: forbidden dependency {package} in {directory}")


def check_contracts(root):
    for file in sorted(Path(root).rglob("*")):
        if file.suffix not in {".go", ".sql", ".json", ".yaml", ".yml"}:
            continue
        source = file.read_text()
        rules = [("provider", CONTRACT)]
        if (root == "core" and file.suffix == ".go"
                and not file.name.endswith("_test.go") and "testdata" not in file.parts):
            rules.extend([("harness", HARNESS_CONTRACT), ("execution mode", MODE_CONTRACT)])
        for kind, pattern in rules:
            if match := pattern.search(source):
                line = source.count("\n", 0, match.start()) + 1
                sys.exit(f"{file}:{line}: {kind} contract {match.group()!r}")


if __name__ == "__main__":
    os.environ["GOWORK"] = "off"
    for parent in ("core", "libs", "cmd", "internal", "modules"):
        for mod in Path(parent).rglob("go.mod"):
            if str(mod.parent) not in ALLOWED:
                sys.exit(f"unlisted module {mod.parent}")
    for root, deps in ALLOWED.items():
        if not Path(root).is_dir():
            continue
        if root not in ("cmd", "internal") and not Path(root, "go.mod").is_file():
            if root in PROVIDER_DIRS and not any(Path(root).rglob("*.go")):
                manifest = json.loads(Path(root, "module.json").read_text())
                if not manifest.get("binary") and manifest.get("assets"):
                    continue
            sys.exit(f"{root}: missing go.mod")
        check_imports(root, (root, *deps))
        check_imports(root, (root, *deps), "tmux")
        if root not in PROVIDER_DIRS:
            check_contracts(root)
