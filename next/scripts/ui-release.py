"""Package the optional UI and validate the combined release before publication."""
import gzip
import hashlib
import io
import json
from pathlib import Path
import re
import shutil
import sys
import tarfile

ROOT = Path(__file__).resolve().parents[1]
MACHINES = {"x86_64": 62, "aarch64": 183}
PROGRAMS = {"tariboy", "tariboyd", "tariboy-mail", "tariboy-shim"}
BINARY = "ui/tariboy-module-ui"
LIMIT = 128 << 20


def require(condition, name):
    if not condition:
        raise ValueError(f"invalid release asset: {name}")


def check_identity(version, commit):
    require(version == (ROOT / "scripts/release-version.txt").read_text().strip(), version)
    require(re.fullmatch("[0-9a-f]{40}", commit), commit)


def check_file(path, limit=LIMIT):
    require(not path.is_symlink() and path.is_file() and 0 < path.stat().st_size <= limit, path)


def check_directory(directory, names):
    require(not directory.is_symlink() and {p.name for p in directory.iterdir()} == set(names), directory)
    for name in names:
        check_file(directory / name, LIMIT if name.endswith(".tar.gz") else 65536)


def checksums(directory, names):
    return "".join(f"{hashlib.sha256((directory / name).read_bytes()).hexdigest()}  {name}\n"
                   for name in names).encode()


def metadata(version, commit, arch, files):
    return json.dumps(dict(version=version, tag="next-v" + version, commit=commit,
                           platform="linux-" + arch, files=files), sort_keys=True).encode()


def fingerprint(content):
    return dict(size=len(content), sha256=hashlib.sha256(content).hexdigest())


def pack(package, output, version, commit, arch):
    check_identity(version, commit)
    require(arch in MACHINES, arch)
    require(package.is_dir() and not package.is_symlink(), package)
    path = output / f"tariboy-ui_{version}_linux-{arch}.tar.gz"
    files = {}
    with gzip.GzipFile(path, "xb", mtime=0) as stream, tarfile.open(
            fileobj=stream, mode="w", format=tarfile.USTAR_FORMAT) as tar:
        for source in sorted(package.rglob("*")):
            require(not source.is_symlink(), source)
            if source.is_dir():
                continue
            check_file(source)
            name = "ui/" + source.relative_to(package).as_posix()
            content = source.read_bytes()
            files[name] = fingerprint(content)
            item = tarfile.TarInfo(name)
            item.size = len(content)
            item.mode = 0o755 if name == BINARY else 0o644
            tar.addfile(item, io.BytesIO(content))
        info = metadata(version, commit, arch, files)
        item = tarfile.TarInfo("ui-release.json")
        item.size = len(info)
        tar.addfile(item, io.BytesIO(info))
    inspect_archive(path, arch, (version, commit))
    return path


def members(path):
    # Only plain ustar records. Reject extended headers, links and trailing payloads.
    check_file(path)
    seen = set()
    remaining = 512 << 20
    with gzip.open(path) as stream:
        while (header := stream.read(512)) != bytes(512):
            item = tarfile.TarInfo.frombuf(header, "ascii", "strict")
            name = item.name
            require(header[257:263] == b"ustar\0" and item.type == tarfile.REGTYPE
                    and name not in seen and "\\" not in name
                    and not {"", ".", ".."}.intersection(name.split("/")), name)
            seen.add(name)
            remaining -= 512 + item.size + (-item.size % 512)
            require(0 < item.size <= LIMIT and remaining > 0 and len(seen) <= 10000, name)
            content = stream.read(item.size)
            require(len(content) == item.size and not any(stream.read(-item.size % 512)), name)
            yield item, content
        end = stream.read(65537)
        require(512 <= len(end) <= 65536 and not any(end), path)


def inspect_archive(path, arch, ui=None):
    files = {}
    info = None
    for item, content in members(path):
        name = item.name
        executable = name == BINARY if ui else name in PROGRAMS
        require(item.mode == (0o755 if executable else 0o644), name)
        if executable:
            require(len(content) >= 64 and content[:7] == b"\x7fELF\x02\x01\x01"
                    and int.from_bytes(content[16:18], "little") in (2, 3)
                    and int.from_bytes(content[18:20], "little") == MACHINES[arch], name)
        elif ui and name == "ui-release.json":
            info = content
            continue
        elif ui and name in ("ui/module.json", "ui/assets/config/schema.json"):
            require(content == (ROOT / "modules" / name).read_bytes(), name)
        else:
            require(ui and name.startswith("ui/assets/web/"), name)
        files[name] = fingerprint(content)
    if ui:
        version, commit = ui
        require({BINARY, "ui/module.json", "ui/assets/config/schema.json",
                 "ui/assets/web/index.html"} <= files.keys()
                and any(name.startswith("ui/assets/web/_next/static/chunks/") and name.endswith(".js")
                        for name in files), path)
        require(info == metadata(version, commit, arch, files), path)
    else:
        require(files.keys() == PROGRAMS, path)


def core_names(version):
    return {f"linux-{arch}": f"tariboy_{version}_linux-{arch}.tar.gz" for arch in MACHINES}


def ui_names(version):
    return [f"tariboy-ui_{version}_linux-{arch}.tar.gz" for arch in MACHINES]


def verify(directory: Path, version: str, commit: str) -> None:
    check_identity(version, commit)
    core = core_names(version)
    ui = ui_names(version)
    names = ["install.sh", "release.json", *core.values()]
    check_directory(directory, [*names, "SHA256SUMS", *ui, "UI-SHA256SUMS"])
    for filename, group in [("SHA256SUMS", names), ("UI-SHA256SUMS", ui)]:
        require((directory / filename).read_bytes() == checksums(directory, group), filename)
    require((directory / "install.sh").read_bytes() == (ROOT / "scripts/install.sh").read_bytes(), "install.sh")
    archives = {key: dict(name=name, size=(directory / name).stat().st_size) for key, name in core.items()}
    manifest = dict(channel="next", version=version, tag="next-v" + version, commit=commit,
                    format=1, archives=archives)
    require((directory / "release.json").read_bytes() == (json.dumps(manifest, indent=2) + "\n").encode(),
            "release.json")
    for arch, name in zip(MACHINES, ui):
        inspect_archive(directory / core["linux-" + arch], arch)
        inspect_archive(directory / name, arch, (version, commit))


def assemble(directory, ui, version, commit):
    check_identity(version, commit)
    check_directory(directory, ["install.sh", "release.json", "SHA256SUMS", *core_names(version).values()])
    names = ui_names(version)
    check_directory(ui, names)
    for name in names:
        with (directory / name).open("xb") as target, (ui / name).open("rb") as source:
            shutil.copyfileobj(source, target)
    with (directory / "UI-SHA256SUMS").open("xb") as target:
        target.write(checksums(directory, names))
    verify(directory, version, commit)


if __name__ == "__main__":
    command, version, commit, directory, *args = sys.argv[1:]
    directory = Path(directory)
    if command == "pack":
        arch, package, dest = args
        path = pack(Path(package), directory, version, commit, arch)
        with tarfile.open(path) as archive:
            archive.extractall(dest, filter="data")
    elif command == "assemble":
        assemble(directory, Path(args[0]), version, commit)
    elif command == "verify":
        verify(directory, version, commit)
    else:
        sys.exit("expected pack, assemble or verify")
