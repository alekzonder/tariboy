import contextlib
import hashlib
import io
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True
import module_names as names


class ModuleNames(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        subprocess.run(["git", "init", "-q"], cwd=self.root, check=True)
        root = patch.object(names, "ROOT", self.root)
        root.start()
        self.addCleanup(root.stop)
        self.table = self.root / names.TABLE
        self.table.parent.mkdir(parents=True)
        self.table.write_text(names.HEADER + "\n")

    def run_mode(self, mode, expected):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            result = names.main([mode])
        self.assertEqual(result, expected, out.getvalue())
        return out.getvalue()

    def allow(self, path, token, line, owner, stage="-", count=1):
        digest = hashlib.sha256(line.encode()).hexdigest()[:16]
        hashes = ",".join([digest] * count)
        with self.table.open("a") as out:
            print(path, "text", token, count, owner, stage, hashes, sep="\t", file=out)

    def test_paths_and_tokens(self):
        self.assertEqual(names.scan("Plugins/empty", b""), [("path", "Plugins")])
        self.assertEqual(names.scan("x.yaml", "plugins: ПЛАГИНЫ".encode()),
                         [("1", "plugins"), ("1", "ПЛАГИНЫ")])
        self.assertEqual(names.scan("x.go", b"\nvar myPlUgInID Plugin"),
                         [("2", "myPlUgInID"), ("2", "Plugin")])
        (self.root / "ignored").write_text("plugins")
        (self.root / ".gitignore").write_text("ignored")
        (self.root / "link").symlink_to("ignored")
        self.run_mode("--check", 0)
        (self.root / "PluginLink").symlink_to("ignored")
        self.assertIn("PluginLink", self.run_mode("--check", 1))

    def test_foreign_identifier_is_exact(self):
        path = "Cargo.toml"
        line = 'tauri-plugin-dialog = "2"'
        source = self.root / path
        source.write_text(line)
        self.allow(path, "tauri-plugin-dialog", line, owner="external:tauri")
        self.run_mode("--final", 0)
        source.write_text(line + " # MyPlugin")
        self.assertIn("MyPlugin", self.run_mode("--final", 1))
        source.write_text(line + "\n" + line)
        self.run_mode("--final", 1)
        source.write_text("")
        self.assertIn("stale", self.run_mode("--final", 1))
        self.run_mode("--check", 1)

    def test_repeated_lines_must_match_count_and_content(self):
        source = self.root / "build.gradle.kts"
        line = "plugins {"
        self.allow(source.name, "plugins", line, owner="external:gradle-api", count=2)
        source.write_text(line + "\n  " + line)
        self.run_mode("--check", 0)
        source.write_text(line + "\n" + line + " // changed")
        self.run_mode("--check", 1)
        source.write_text(line)
        self.run_mode("--final", 1)

    def test_scanner_examples_have_exact_limits(self):
        path = "scripts/module_names_test.py"
        source = self.root / path
        source.write_text("Plugin")
        self.allow(path, "Plugin", "Plugin", owner="scanner")
        self.run_mode("--final", 0)
        source.write_text("Plugin\nPlugin")
        self.run_mode("--final", 1)
        self.allow("other.py", "Plugin", "Plugin", owner="scanner")
        self.run_mode("--check", 2)

    def test_product_allowances_are_invalid(self):
        self.allow("cmd.go", "plugin", "plugin", owner="host", stage="4")
        for mode in ("--check", "--final"):
            self.run_mode(mode, 2)

    def test_removed_name_cannot_return(self):
        (self.root / "cmd.go").write_text("plugin")
        self.assertIn("cmd.go:1", self.run_mode("--report", 0))
        for mode in ("--check", "--final"):
            self.run_mode(mode, 1)

    def test_invalid_budget_and_read_error(self):
        self.table.write_text("bad row")
        self.run_mode("--check", 2)
        self.table.write_text(names.HEADER + "\n")
        file = self.root / "file"
        file.touch()
        subprocess.run(["git", "add", "file"], cwd=self.root, check=True)
        file.unlink()
        self.run_mode("--check", 2)


if __name__ == "__main__":
    unittest.main()
