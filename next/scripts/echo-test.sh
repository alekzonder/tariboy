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

make BINDIR="$tmp/bin" build-module echo
test -x "$tmp/bin/modules/echo/echo"
cmp modules/echo/module.json "$tmp/bin/modules/echo/module.json"
go build -o "$tmp/bin/" ./cmd/tariboy-shim ./cmd/tariboy-mail

cd "$tmp"
cp -R "$root/scripts/testdata/echo-host/." .
go mod init example.com/host
repo=github.com/alekzonder/tariboy/next
go mod edit -replace "$repo=$root" -require "$repo@v0.0.0"
for mod in core modules/echo libs/harnesskit libs/operationkit libs/commandkit libs/diagnostickit libs/imagekit libs/mailkit libs/rpckit libs/moduleproto; do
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
make BINDIR=bin build-module relay
go vet ./...
mkdir home
env -i HOME="$tmp/home" SHELL=/bin/sh PATH="$tmp/bin:/usr/bin:/bin" \
    TARIBOY_BASE_DIR="$tmp/base" TARIBOY_RUNTIME_DIR="$tmp/run" \
    TARIBOY_STUB_HARNESS="$tmp/stub" ./host
