#!/usr/bin/env bash
# Run from next/ after installing the SDK's Playwright Chromium.
set -euo pipefail
tmp=$(mktemp -d /tmp/tb-browser.XXXXXXXX)
trap 'rm -r "$tmp"' EXIT
if [[ -z ${1:-} ]]; then
    go build -o "$tmp/" ./cmd/tariboyd ./cmd/tariboy ./cmd/tariboy-shim ./cmd/tariboy-mail
fi
cache="${XDG_CACHE_HOME:-$HOME/.cache}"
if [[ $OSTYPE == darwin* ]]; then cache="$HOME/Library/Caches"; fi
env -i PATH="$PATH" HOME="$tmp" TARIBOY_BASE_DIR="$tmp/data" TARIBOY_RUNTIME_DIR="$tmp/run" \
    TARIBOY_BROWSER_BIN="${1:-$tmp}" PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$cache/ms-playwright}" \
    node --experimental-strip-types --test --test-concurrency=1 sdk/typescript/{browser,daemon}.test.ts
