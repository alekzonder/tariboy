"""Upgrade an actual daemon with a live shim. Only fixture builds get an offline transport."""
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess as sp
import sys
import tarfile
import tempfile
import time

if sys.platform != "linux":
    sys.exit(0)

source = Path.cwd()
programs = ("tariboy", "tariboyd", "tariboy-shim", "tariboy-mail")
transport = """package main
import ("net/http"; "os"; "path/filepath")
type fixture struct{}
func (fixture) RoundTrip(req *http.Request) (*http.Response,error) {
    file,err:=os.Open(filepath.Join(os.Getenv("HOME"),"downloads",filepath.Base(req.URL.Path)))
    if err!=nil{return nil,err}
    return &http.Response{StatusCode:200,Body:file,Header:http.Header{}},nil
}
func init(){http.DefaultTransport=fixture{}}
"""


def package(root, v, assets):
    binary = root / v
    binary.mkdir()
    original = source / "internal/version/version.go"
    override = root / "version.go"
    override.write_text(original.read_text().replace(
        Path("scripts/release-version.txt").read_text().strip(), v))
    overlay = root / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {
        str(original): str(override),
        str(source / "cmd/tariboy/fixture.go"): str(root / "fixture.go"),
    }}))
    sp.run(["go", "build", "-overlay", overlay, "-o", str(binary) + "/", "./cmd/..."], check=True)
    name = f"tariboy_{v}_linux-{platform.machine()}.tar.gz"
    with tarfile.open(assets / name, "w:gz", compresslevel=1) as archive:
        for program in programs:
            archive.add(binary / program, arcname=program)
    archives = {p: dict(name=f"tariboy_{v}_{p}.tar.gz", size=(assets / name).stat().st_size)
                for p in ("linux-x86_64", "linux-aarch64")}
    manifest = dict(version=v, tag="next-v"+v, commit="1"*40, format=1, channel="next", archives=archives)
    (assets / "release.json").write_text(json.dumps(manifest))
    with (assets / "SHA256SUMS").open("w") as sums:
        for filename in ["install.sh", "release.json", *(x["name"] for x in archives.values())]:
            file = assets / filename
            digest = hashlib.sha256(file.read_bytes() if file.exists() else b"fixture").hexdigest()
            print(digest, filename, file=sums)
    return binary / "tariboy"


def verify(root):
    (root / "fixture.go").write_text(transport)
    first, second = root / "first", root / "downloads"
    first.mkdir()
    second.mkdir()
    cli = package(root, "0.900.0", first)
    package(root, "0.900.1", second)
    stub = root / "stub"
    stub.write_text(f"#!/bin/sh\necho start >>{root}/starts\nwhile [ ! -e {root}/done ]; do sleep .1; done\n")
    stub.chmod(0o700)
    env = dict(HOME=root, PATH="/usr/bin:/bin", TARIBOY_BASE_DIR=root/"data",
               TARIBOY_RUNTIME_DIR=root/"run", TARIBOY_SHELL_ENV="1", TARIBOY_STUB_HARNESS=stub)

    def call(*args, reject=False):
        result = sp.run([cli, "--json", *args], env=env, cwd=root, capture_output=True, timeout=40)
        assert bool(result.returncode) == reject, (args, result.stderr)
        if reject:
            return result.stderr + result.stdout
        else:
            return json.loads(result.stdout)

    call("_install", "0.900.0", first)
    cli = root / ".local/bin/tariboy"
    call("rollback", reject=True)
    image = root / "sample"
    image.mkdir()
    (image / "Tariboyfile.yaml").write_text("schema_version: 4\nprompts:\n  - file: ./role.md\n")
    (image / "role.md").write_text("wait")
    try:
        initial = call("daemon", "start")
        assert b"configuration differs" in call("--proxy-transcript-bodies=false", "update", "0.900.1", reject=True)
        assert call("daemon", "status") == initial
        call("image", "build", image, "--name", "sample")
        call("agent", "create", "worker", "--image", "sample", "--harness", "stub", "--permission-mode", "default")
        it = call("iteration", "start", "worker")["id"]
        for _ in range(150):
            if (root/"starts").exists():
                break
            time.sleep(.1)
        assert (root/"starts").exists()
        call("update", "0.900.1", "--cleanup", "--keep", "1")
        new = call("daemon", "status")
        assert new["pid"] != initial["pid"] and new["version"] == "0.900.1", new
        assert call("iteration", "get", it)["status"] == "running"
        call("rollback")
        assert call("daemon", "status")["version"] == "0.900.0"
        (root / "done").touch()
        for _ in range(100):
            if call("iteration", "get", it)["status"] == "completed":
                break
            time.sleep(.1)
        else:
            raise TimeoutError("iteration did not finish")
        assert (root/"starts").read_text() == "start\n"
    finally:
        (root / "done").touch()
        call("daemon", "stop")
    call("update", "0.900.1")
    assert call("daemon", "status")["status"] == "stopped"
    assert call("version")["version"] == "0.900.1"


with tempfile.TemporaryDirectory(dir="/tmp", prefix="tbu.") as home:
    verify(Path(home))
print("upgrade, live iteration, rollback and stopped daemon passed")
