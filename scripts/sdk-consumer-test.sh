#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd -P)"
module=github.com/alekzonder/tariboy/sdk
tmp="$(mktemp -d /tmp/sdk-consumer.XXXXXXXX)"
trap 'rm -rf -- "$tmp"' EXIT
export GOWORK=off
deps="$(go env GOMODCACHE)/cache/download"
export GOMODCACHE="$tmp/cache" GOFLAGS="-modcacherw -trimpath"
mkdir "$tmp/consumer"
cd "$tmp/consumer"
cp "$root"/sdk/examples/echo/*.go .
go mod init example.org/echo

if (( $# )); then
  if [[ $# != 1 || ! $1 =~ ^[0-9a-f]{40}$ ]]; then
    echo "usage: $0 [published-commit-sha]" >&2
    exit 2
  fi
  go get "$module@$1"
else
  version=v0.0.0-local
  python3 - "$root/sdk" "$tmp/proxy" "$module" "$version" <<'PY'
import json
from pathlib import Path
import sys
import zipfile

src, proxy, module, version = sys.argv[1:]
dest = Path(proxy, module, "@v")
dest.mkdir(parents=True)
(dest / f"{version}.info").write_text(json.dumps({"Version": version, "Time": "2000-01-01T00:00:00Z"}))
(dest / f"{version}.mod").write_bytes(Path(src, "go.mod").read_bytes())
with zipfile.ZipFile(dest / f"{version}.zip", "w") as archive:
    for path in Path(src).rglob("*"):
        if path.is_file() and not path.is_symlink():
            archive.write(path, f"{module}@{version}/{path.relative_to(src)}")
PY
  # Only the archive can supply the SDK. Then reuse locked third-party downloads.
  export GONOPROXY=none
  go mod edit -require="$module@$version"
  GOPROXY="file://$tmp/proxy" GONOSUMDB="$module" go mod download "$module"
  export GOPROXY="file://$deps"
  cat "$root/sdk/go.sum" >>go.sum
fi

go test -mod=mod -count=1 ./...
go build -o echo .
./echo manifest | python3 -c '
import json, sys
m = json.load(sys.stdin)
if (m["protocol_version"], m["name"], m["exec"], m["api"]["commands"][0]["path"]) != (2, "echo", "echo", "echo.say"):
    sys.exit("unexpected echo manifest")
'

shopt -s nullglob
for name in counter mirror greeter; do
  mkdir "$tmp/$name"
  cd "$tmp/$name"
  cp "$tmp/consumer"/go.{mod,sum} "$root/sdk/examples/$name/"*.{go,sql} .
  go mod edit -module="example.org/$name"
  go test -mod=readonly -count=1 ./...
  go build -mod=readonly -o "$name" .
  "./$name" manifest | python3 -c '
import json, sys
m = json.load(sys.stdin)
if (m["protocol_version"], m["name"], m["exec"]) != (2, sys.argv[1], sys.argv[1]):
    sys.exit("unexpected module manifest")
' "$name"
done
