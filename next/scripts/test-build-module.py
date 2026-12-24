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

    # A UI-only build must neither run Go nor change the host's exported files.
    sample = root / "modules/sample"
    ui = sample / "ui"
    ui.mkdir(parents=True)
    (sample / "module.json").write_text(json.dumps({
        "name": "sample", "version": "1", "protocol": 1, "assets": {"ui": "assets/ui"}
    }))
    (ui / "package.json").write_text("{}")
    (ui / "manifest.json").write_text('{"id":"sample","version":"1","entry":"index.js"}')
    (root / "go").write_text("#!/bin/sh\nexit 1\n")
    (root / "Makefile").write_text("npm-deps: ; touch installed\n")
    (root / "npm").write_text("""#!/bin/sh
set -eu
test -e installed
test "$*" = "run build -w ./modules/sample/ui"
mkdir -p modules/sample/ui/dist
echo entry > modules/sample/ui/dist/index.js
""")
    (root / "npm").chmod(0o700)
    os.environ["PATH"] = str(root) + ":" + os.environ["PATH"]
    build(name="sample")
    package = root / "bin/modules/sample"
    assert sorted(p.name for p in package.iterdir()) == ["assets", "module.json"]
    assert (package / "assets/ui/index.js").read_text() == "entry\n"
    assert (package / "assets/ui/manifest.json").read_bytes() == (ui / "manifest.json").read_bytes()
    assert (root / "ui/out/index.html").read_text() == "export\n"
    (ui / "dist/index.js").unlink()
    (ui / "dist/index.js").symlink_to(root / "go")
    build(False, "sample")
    assert (root / "go").read_text() == "#!/bin/sh\nexit 1\n"
