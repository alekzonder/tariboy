"""Exercise the guard with local Go modules and no network."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

PROJECT = "github.com/alekzonder/tariboy/next"
GUARD = Path(__file__).resolve().with_name("core-boundaries.py")


class Boundaries(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.write("core/go.mod", f"""module {PROJECT}/core
go 1.26.3
require {PROJECT} v0.0.0
replace {PROJECT} => ..
""")
        self.write("go.mod", f"module {PROJECT}\ngo 1.26.3\n")
        self.write("sdk/sdk.go", "package sdk\n")
        self.write("core/core.go", "package core\n")

    def write(self, name, data):
        file = self.root / name
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(data)

    def check_guard(self, violation=None):
        result = subprocess.run(
            [sys.executable, GUARD], cwd=self.root, capture_output=True, text=True,
            env=dict(os.environ, GOPROXY="off"),
        )
        self.assertEqual(result.returncode, int(bool(violation)), result.stderr)
        if violation:
            self.assertIn(violation, result.stderr)

    def test_original_tree(self):
        old = PROJECT.removesuffix("/next") + "/libs/imagekit"
        with tempfile.TemporaryDirectory() as external:
            Path(external, "go.mod").write_text(f"module {old}\ngo 1.26.3\n")
            Path(external, "lib.go").write_text("package imagekit\n")
            with (self.root / "core/go.mod").open("a") as file:
                file.write(f"require {old} v0.0.0\nreplace {old} => {external}\n")
            self.write("core/old.go", f'package core\nimport _ "{old}"\n')
            self.check_guard("forbidden dependency " + old)

    def test_harness_rules(self):
        self.write("core/adapter_test.go", 'package core\nconst fixture = "codex"\n')
        self.write("core/testdata/adapter.go", 'package main\nconst name = "claude"\n')
        self.write("core/core.go", 'package core\ntype Page struct { Cursor string `json:"cursor"` }\n')
        self.check_guard()
        for value in ('"codex"', '`claude`', '"opencode"', '"cursor"', '"stub"',
                      'harnesskit.CodexErrorModel', '"model_not_found"'):
            with self.subTest(value=value):
                self.write("core/core.go", f"package core\nvar name = {value}\n")
                self.check_guard("harness contract")

    def test_execution_mode_dispatch(self):
        for expression in ('if it.ExecutionMode == "session" {}', 'if cfg.Mode != "tmux" {}', 'switch c.ExecutionMode {}'):
            with self.subTest(expression=expression):
                self.write("core/core.go", f"package core\nfunc run() {{ {expression} }}\n")
                self.check_guard("execution mode contract")

    def test_imports(self):
        for file in ("direct.go", "only_test.go"):
            with self.subTest(file=file):
                self.write(f"core/{file}", f'package core\nimport _ "{PROJECT}/sdk"\n')
                self.check_guard("forbidden dependency " + PROJECT + "/sdk")
                (self.root / "core" / file).unlink()

    def test_tagged_import(self):
        for path, package in (("internal/cli", "cli"), ("cmd/app", "main"), ("core", "core")):
            with self.subTest(path=path):
                file = f"{path}/tagged_test.go"
                self.write(f"{path}/base.go", f"package {package}\n")
                self.write(file, f'//go:build tmux\n\npackage {package}\nimport _ "{PROJECT}/sdk"\n')
                self.check_guard("forbidden dependency " + PROJECT + "/sdk")
                (self.root / file).unlink()

    def test_transitive(self):
        self.write("libs/rpckit/go.mod", f"module {PROJECT}/libs/rpckit\ngo 1.26.3\n")
        self.write("libs/rpckit/bridge.go", f'package bridge\nimport _ "{PROJECT}/sdk"\n')
        with (self.root / "core/go.mod").open("a") as file:
            file.write(f"require {PROJECT}/libs/rpckit v0.0.0\nreplace {PROJECT}/libs/rpckit => ../libs/rpckit\n")
        self.write("core/core.go", f'package core\nimport _ "{PROJECT}/libs/rpckit"\n')
        self.check_guard("core: forbidden dependency " + PROJECT + "/sdk")
        self.write("libs/rpckit/bridge.go", "package bridge\n")
        self.check_guard()

    def test_facade(self):
        self.write("core/internal/run/run.go", f'package run\nimport _ "{PROJECT}/core"\n')
        self.check_guard("forbidden dependency " + PROJECT + "/core")

    def test_operator_kits(self):
        for name in ("commandkit", "diagnostickit", "harnesskit", "logkit", "operationkit"):
            mod = f"libs/{name}"
            self.write(f"{mod}/go.mod", f"""module {PROJECT}/{mod}
go 1.26.3
require {PROJECT} v0.0.0
replace {PROJECT} => ../..
""")
            self.write(f"{mod}/lib.go", f"package {name}\n")
        self.check_guard()
        self.write("libs/operationkit/lib.go", f'package operationkit\nimport _ "{PROJECT}/sdk"\n')
        self.check_guard("libs/operationkit: forbidden dependency " + PROJECT + "/sdk")

    def test_provider_imports(self):
        self.write("modules/sample/go.mod", f"""module {PROJECT}/modules/sample
go 1.26.3
require {PROJECT} v0.0.0
replace {PROJECT} => ../..
""")
        self.write("modules/sample/module.json", '{"name":"sample"}')
        self.write("modules/sample/main.go", 'package main\nimport _ "' + PROJECT + '/sdk"\nfunc main() {}\n')
        self.check_guard("modules/sample: forbidden dependency " + PROJECT + "/sdk")

    def test_ui_only(self):
        self.write("modules/sample/module.json", '{"name":"sample","assets":{"ui":"assets/ui"}}')
        self.check_guard()
        self.write("modules/sample/main.go", "package main\n")
        self.check_guard("modules/sample: missing go.mod")

    def test_reserved_provider(self):
        self.write("modules/rpc/go.mod", f"module {PROJECT}/modules/rpc\ngo 1.26.3\n")
        self.write("modules/rpc/module.json", '{"name":"rpc"}')
        self.write("modules/rpc/main.go", 'package main\nfunc main() {}\n')
        self.check_guard("unlisted module modules/rpc")

    def test_unlisted_module(self):
        self.write("core/hidden/go.mod", "module example.com/hidden\ngo 1.26.3\n")
        self.check_guard("unlisted module core/hidden")

    def test_external_package(self):
        self.write("core/api_test.go", "package core_test\n")
        self.check_guard()

    def test_apps(self):
        self.write("cmd/app/main.go", f'package main\nimport _ "{PROJECT}/sdk"\nfunc main() {{}}\n')
        self.check_guard("forbidden dependency " + PROJECT + "/sdk")

    def test_application_library(self):
        self.write("internal/cli/cli.go", f'package cli\nimport _ "{PROJECT}/sdk"\n')
        self.check_guard("forbidden dependency " + PROJECT + "/sdk")

    def test_contracts(self):
        self.write("core/core.go", 'package core\nconst text = "background tasks, process groups, stores messages"\n')
        self.check_guard()
        for name, source in (
            ("schema.sql", "CREATE TABLE tasks(id INTEGER);"),
            ("schema.sql", "SELECT group_id FROM agents"),
            ("schema.sql", "CREATE TABLE task_runs(id INTEGER);"),
            ("schema.sql", "SELECT * FROM scheduled_mail"),
            ("execute.go", 'package core\nconst module = "tasks"'),
            ("model.go", 'package core\nconst provider = "groups"'),
            ("execute.go", 'package core\nfunc run(s string) { switch s { case "tasks": } }'),
            ("execute.go", 'package core\nfunc skip(module struct{ Name string }) bool { return module.Name == "telegram" }'),
            ("permissions.yaml", "permissions:\n  - tasks.read\n"),
            ("permissions.json", '["core.tasks.list"]'),
            ("schema.sql", "CREATE TABLE echo_messages(id INTEGER);"),
            ("permissions.json", '["tasks.read"]'),
            ("execute_test.go", 'package core\nconst key = "TARIBOY_TASK_ID"'),
            ("model.go", 'package core\ntype Model struct { EpicID int }'),
        ):
            with self.subTest(source=source):
                self.write("core/" + name, source)
                self.check_guard("core/" + name + ":")
                (self.root / "core" / name).unlink()


if __name__ == "__main__":
    unittest.main()
