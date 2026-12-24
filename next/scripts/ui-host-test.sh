#!/usr/bin/env bash
# Run from next/. Only the build uses Node.
set -euo pipefail
tmp=$(mktemp -d /tmp/tb-ui.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
if [[ -z ${1:-} ]]; then
    make build-core BINDIR="$tmp/bin"
fi
bin=${1:-$tmp/bin}
if [[ $# -lt 2 ]]; then
    make build-module ui BINDIR="$bin"
fi

python3 -I - "$tmp" "$bin" "${2:-$bin/modules/ui}" <<'PY'
from http.client import HTTPConnection
import json
from pathlib import Path
import socket
import subprocess
import sys

home, binaries, pkg = (Path(arg).absolute() for arg in sys.argv[1:])
env = dict(HOME=home, PATH=str(binaries), TARIBOY_SHELL_ENV="1",
           TARIBOY_BASE_DIR=home / "data", TARIBOY_RUNTIME_DIR=home / "run",
           TARIBOY_CONFIG=home / "daemon.yaml")


def cli(*args):
    subprocess.run([binaries / "tariboy", "--json", *args], env=env, check=True, timeout=30)


def get(addr, path, status=200):
    conn = HTTPConnection(addr, timeout=15)
    try:
        conn.request("GET", path)
        response = conn.getresponse()
        assert response.status == status, (addr, path, response.status)
        return response.read()
    finally:
        conn.close()


def closed(addr):
    host, port = addr.split(":")
    with socket.socket() as sock:
        sock.settimeout(1)
        assert sock.connect_ex((host, int(port))) != 0, addr


with socket.socket() as a, socket.socket() as b, socket.socket() as c:
    addresses = []
    for sock in (a, b, c):
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        assert port != 9990
        addresses.append(f"127.0.0.1:{port}")
    daemon, first, second = addresses

(home / "daemon.yaml").write_text(f"""mode: local
listen: {daemon}
allowed_origins: http://{first},http://{second}
proxy:
  enabled: false
""")
cli("daemon", "start")
try:
    cli("module", "install", pkg, "--approved", '{"methods":["core.module.assets"]}')
    cli("module", "config", "set", "ui", "listen", first)
    cli("module", "enable", "ui")
    web = pkg / "assets/web"
    index = (web / "index.html").read_bytes()
    assert get(first, "/") == get(first, "/w/default/threads/new") == index
    chunk = next((web / "_next/static/chunks").rglob("*.js"))
    path = "/" + chunk.relative_to(web).as_posix()
    assert get(first, path) == chunk.read_bytes()
    assert json.loads(get(first, "/ui/config")) == {}
    assert json.loads(get(first, "/ui/modules")) == []
    for route in ["/", "/w/default/threads/new", path, "/ui/config", "/ui/modules"]:
        get(daemon, route, 404)
    cli("module", "config", "set", "ui", "listen", second)
    cli("module", "config", "set", "ui", "default_server.url", "http://" + daemon)
    assert get(first, "/") == index
    cli("module", "restart", "ui")
    closed(first)
    assert json.loads(get(second, "/ui/config")) == {
        "default_server": {"name": "Local", "url": "http://" + daemon, "mode": "local"}
    }
    cli("module", "disable", "ui")
    closed(second)
finally:
    cli("daemon", "stop")
PY
