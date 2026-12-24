"""Check incremental packaging without Node or a compiler."""
from pathlib import Path
import json
import os
import shutil
import subprocess
import tempfile


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    (root / "scripts").mkdir()
    shutil.copy("scripts/build-module.py", root / "scripts")
    shutil.copytree("modules/ui", root / "modules/ui")
    (root / "Makefile").write_text("ui-build: ; mkdir -p ui/out && echo export > ui/out/index.html\n")
    (root / "go").write_text('#!/bin/sh\ntest "$GOWORK" = off && touch "$4"\n')
    (root / "go").chmod(0o700)

    def build(ok=True, name="ui"):
        result = subprocess.run(["python3", "scripts/build-module.py", name, "bin"],
                                env=dict(os.environ, GO=str(root / "go")), cwd=root,
                                capture_output=True, text=True)
        assert (result.returncode == 0) == ok, result

    build()
    assets = root / "bin/modules/ui/assets"
    manifest = json.loads((assets.parent / "module.json").read_text())
    assert set(manifest["private_assets"]) == {"web", "config"}
    assert (assets / "web/index.html").read_text() == "export\n"
    assert (assets / "config/schema.json").is_file()
    stale = assets / "web/old.js"
    stale.touch()
    build()
    assert not stale.exists()
    for path in [root / "ui/out/index.js", root / "modules/ui/assets/config/link", stale]:
        path.symlink_to(root / "go")
        build(False)
        path.unlink()

    tasks = root / "modules/tasks"
    tasks.mkdir()
    shutil.copy("modules/tasks/module.json", tasks)
    (root / "Makefile").unlink()
    build(name="tasks")
    assert (root / "bin/modules/tasks/ttasks").is_file()
