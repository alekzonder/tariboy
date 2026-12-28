#!/usr/bin/env bash
# Pass a published commit to test the remote module without local replacements.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d /tmp/tb-consumer.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export GOWORK=off
mkdir "$tmp/bin" "$tmp/home"
go build -C "$root" -o "$tmp/bin/" ./cmd/tariboy-shim ./cmd/tariboy-mail

cd "$tmp"
cp "$root/scripts/testdata/core-consumer/main.go" .
go mod init example.com/consumer
repo=github.com/alekzonder/tariboy/next
if [[ $# -eq 0 ]]; then
    for mod in core libs/resourcekit libs/harnesskit libs/operationkit libs/commandkit libs/diagnostickit libs/imagekit libs/skillkit libs/mailkit libs/rpckit libs/moduleproto; do
        go mod edit -replace "$repo/$mod=$root/$mod"
    done
    go mod edit -require "$repo/core@v0.0.0"
elif [[ $1 == --published-deps ]]; then
    go mod edit -replace "$repo/core=$root/core" -require "$repo/core@v0.0.0"
else
    go get "$repo/core@$1"
    go list -m "$repo/libs/imagekit" "$repo/libs/moduleproto" "$repo/libs/rpckit"
fi
go build -mod=mod -o consumer .

cat > stub <<'STUB'
#!/bin/sh
set -eu
if grep -q scheduled "$1"; then
    test "$TARIBOY_AGENT" = bob
    exit 0
fi
grep -q exchange "$1"
case "$TARIBOY_AGENT" in
    alice) exec tmail send --to agent:bob --text ping ;;
    bob)
        ! grep -q ping "$1"
        id=$(tmail current | awk 'NR == 1 {print $1}')
        exec tmail reply "$id" pong ;;
    *) exit 1 ;;
esac
STUB
chmod 700 stub

env -i HOME="$tmp/home" SHELL=/bin/sh PATH="$tmp/bin:/usr/bin:/bin" \
    TARIBOY_BASE_DIR="$tmp/base" TARIBOY_RUNTIME_DIR="$tmp/run" \
    TARIBOY_STUB_HARNESS="$tmp/stub" ./consumer
