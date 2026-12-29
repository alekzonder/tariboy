#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
tmp=$(mktemp -d /tmp/tb-echo.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export GOWORK=off

reject() {
    if make -n build-module "$@" >"$tmp/output" 2>&1 || [[ -e "$tmp/injected" ]]; then
        echo "accepted invalid module goals: $*" >&2
        exit 1
    fi
}
reject
reject ../echo
reject 'echo%'
reject echo check
reject check
reject '$(shell touch '"$tmp"'/injected)'
reject "echo'; touch $tmp/injected; #"

make build-module echo BINDIR="$tmp/bin"
test -x "$tmp/bin/modules/echo/echo"
cmp modules/echo/module.json "$tmp/bin/modules/echo/module.json"
cmp modules/echo/ui/manifest.json "$tmp/bin/modules/echo/assets/ui/manifest.json"
test -s "$tmp/bin/modules/echo/assets/ui/index.js"
test -s "$tmp/bin/modules/echo/assets/ui/styles.css"
go build -o "$tmp/bin/" ./cmd/tariboy-shim ./cmd/tariboy-mail

cd "$tmp"
cp -R "$root/scripts/testdata/echo-host/." .
go mod init example.com/host
repo=github.com/alekzonder/tariboy/next
go mod edit -replace "$repo=$root" -require "$repo@v0.0.0"
for mod in core modules/echo libs/resourcekit libs/skillkit libs/harnesskit libs/operationkit libs/commandkit libs/diagnostickit libs/imagekit libs/mailkit libs/rpckit libs/moduleproto; do
    go mod edit -replace "$repo/$mod=$root/$mod"
done
go mod edit -require "$repo/core@v0.0.0" -require "$repo/modules/echo@v0.0.0"
go build -mod=mod -o host .
mkdir scripts
cp "$root/scripts/build-module.py" scripts/
cp "$root/Makefile" .
mkdir modules/check
printf '{"name":"check","binary":"check"}\n' >modules/check/module.json
reject check
make build-module relay BINDIR=bin
# Repackage the UI alone, without a Go build or a provider process.
mkdir modules/echo
cp -R bin/modules/echo/assets modules/echo/
printf '{"name":"echo","version":"1.0","protocol":1,"assets":{"ui":"assets/ui"}}\n' >modules/echo/module.json
make build-module echo GO=false BINDIR=standalone
diff -r bin/modules/echo/assets standalone/modules/echo/assets
test ! -e standalone/modules/echo/echo
go vet ./...
mkdir home
env -i HOME="$tmp/home" SHELL=/bin/sh PATH="$tmp/bin:/usr/bin:/bin" \
    TARIBOY_BASE_DIR="$tmp/base" TARIBOY_RUNTIME_DIR="$tmp/run" \
    TARIBOY_STUB_HARNESS="$tmp/stub" ./host
