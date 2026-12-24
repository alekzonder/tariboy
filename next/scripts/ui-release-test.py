"""Exercise release validation offline with tiny, non-executable ELF fixtures."""
import hashlib
import io
from pathlib import Path
import runpy
import subprocess
import tarfile
import tempfile

version = Path("scripts/release-version.txt").read_text().strip()
commit = "1" * 40
release = runpy.run_path("scripts/ui-release.py")
verify = release["verify"]


def rejected(function, *args):
    try:
        function(*args)
    except ValueError:
        return
    raise AssertionError(f"accepted invalid release: {args}")


def sums(directory, filename, names):
    (directory / filename).write_text("".join(
        f"{hashlib.sha256((directory / name).read_bytes()).hexdigest()}  {name}\n"
        for name in names))


def check_download(assets):
    snippet = Path("docs/docs/modules/ui.mdx").read_text().split("```bash\n", 1)[1].split("\n```", 1)[0]
    script = """
source_dir=$1
version=$2
failure=$3
package=stale
tariboy() { echo "$version"; }
curl() {
    if [[ $failure == download ]]; then return 22; fi
    cp "$source_dir/${!#}" "${!#}"
    if [[ $failure == checksum && ${!#} == *.tar.gz ]]; then
        echo bad >>"${!#}"
    fi
}
tar() {
    if [[ $failure == extract ]]; then echo partial; return 2; fi
    command tar "$@"
}
""" + snippet + """
status=$?
if [[ -n $failure ]]; then
    [[ $status == "$4" && -z ${package:-} ]]
else
    [[ $status == 0 && -f $package/assets/web/index.html ]]
fi
"""
    env = dict(PATH="/usr/bin:/bin", HOME=assets.parent, TMPDIR=assets.parent,
               TARIBOY_BASE_DIR=assets.parent / "base", TARIBOY_RUNTIME_DIR=assets.parent / "run")
    for failure, status in [("", "0"), ("checksum", "1"), ("download", "22"), ("extract", "2")]:
        subprocess.run(["bash", "-s", "--", assets, version, failure, status],
                       input=script, text=True, env=env, check=True)


def check_bundle(root):
    assets, ui, package = root / "assets", root / "ui", root / "package"
    assets.mkdir()
    ui.mkdir()
    web = package / "assets/web"
    (web / "_next/static/chunks").mkdir(parents=True)
    (web / "index.html").write_text("<html></html>")
    (web / "_next/static/chunks/test.js").write_text("ok")
    (package / "assets/config").mkdir()
    for name in ["module.json", "assets/config/schema.json"]:
        (package / name).write_bytes((Path("modules/ui") / name).read_bytes())
    binary = package / "tariboy-module-ui"
    ui_names = []
    for arch, machine in [("x86_64", 62), ("aarch64", 183)]:
        elf = b"\x7fELF\x02\x01\x01" + bytes(9) + bytes([2, 0, machine, 0]) + bytes(44)
        binary.write_bytes(elf)
        binary.chmod(0o755)
        ui_names.append(f"tariboy-ui_{version}_linux-{arch}.tar.gz")
        release["pack"](package, ui, version, commit, arch)
        with tarfile.open(assets / f"tariboy_{version}_linux-{arch}.tar.gz", "w:gz",
                          format=tarfile.USTAR_FORMAT) as tar:
            for program in ["tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"]:
                tar.add(binary, program)
    subprocess.run(["python3", "scripts/release.py", "next-v" + version, commit, assets], check=True)
    missing = ui / ui_names[1]
    missing.rename(root / "held")
    rejected(release["assemble"], assets, ui, version, commit)
    (root / "held").rename(missing)
    link = root / "linked-assets"
    link.symlink_to(assets)
    before = {p: p.read_bytes() for p in assets.iterdir()}
    rejected(release["assemble"], link, ui, version, commit)
    assert {p: p.read_bytes() for p in assets.iterdir()} == before
    release["assemble"](assets, ui, version, commit)
    check_download(assets)
    core_sums = (assets / "SHA256SUMS").read_text().splitlines()
    ui_sums = (assets / "UI-SHA256SUMS").read_text().splitlines()
    files = list(assets.iterdir())
    assert len(core_sums) == 4 and len(ui_sums) == 2 and len(files) == 8
    verify(assets, version, commit)
    rejected(verify, assets, "1.2.3", commit)
    rejected(verify, assets, version, "2" * 40)
    for name in ["SHA256SUMS", "UI-SHA256SUMS"]:
        original = (assets / name).read_bytes()
        (assets / name).write_bytes(b"f" * 64 + original[64:])
        rejected(verify, assets, version, commit)
        (assets / name).write_bytes(original)
    # A complete, checksummed package can still carry the wrong CPU or commit.
    rejected(release["pack"], package, root, version, commit, "x86_64")
    rejected(release["inspect_archive"], assets / ui_names[0], "x86_64", (version, "2" * 40))
    extra = assets / ".unexpected"
    extra.touch()
    rejected(verify, assets, version, commit)
    extra.unlink()
    archive = assets / ui_names[0]
    archive.rename(root / "held")
    archive.symlink_to(root / "held")
    rejected(verify, assets, version, commit)
    archive.unlink()
    (root / "held").rename(archive)
    with tarfile.open(archive) as tar:
        members = [(item, tar.extractfile(item).read()) for item in tar]
    js = "ui/assets/web/_next/static/chunks/test.js"
    for target, change in [(js, "symlink"), (js, "escape"), (js, "executable"), (js, "bytes"),
                           ("ui/tariboy-module-ui", "arch"), ("ui/module.json", "bytes"),
                           ("ui/assets/web/index.html", "missing"), (js, "duplicate")]:
        with tarfile.open(archive, "w:gz", format=tarfile.USTAR_FORMAT) as tar:
            for original, content in members:
                item = tarfile.TarInfo(original.name)
                item.size, item.mode = original.size, original.mode
                if item.name == target:
                    if change == "missing":
                        continue
                    if change == "symlink":
                        item.type, item.linkname = tarfile.SYMTYPE, "/tmp/foreign"
                    if change == "escape":
                        item.name = "ui/assets/web/../../../foreign"
                    if change == "executable":
                        item.mode = 0o755
                    if change == "bytes":
                        content = b"!" * len(content)
                    if change == "arch":
                        content = content[:18] + b"\xb7" + content[19:]
                    if change == "duplicate":
                        tar.addfile(item, io.BytesIO(content))
                tar.addfile(item, io.BytesIO(content))
        # Bad packages must still fail after checksums are generated at assembly.
        sums(assets, "UI-SHA256SUMS", ui_names)
        rejected(verify, assets, version, commit)


with tempfile.TemporaryDirectory() as tmp:
    check_bundle(Path(tmp))
print("optional UI release checks passed")
