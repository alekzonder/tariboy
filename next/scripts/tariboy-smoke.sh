#!/usr/bin/env bash
# Verify the distribution with only the four just-built programs in a fresh home.
set -euo pipefail
tmp=$(mktemp -d /tmp/tb-smoke.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"
for name in tariboy tariboyd tariboy-mail tariboy-shim; do
    cp "${1:-bin}/$name" "$tmp/bin/"
done
version=$(cat scripts/release-version.txt)
cli() {
    env -i HOME="$tmp" PATH="$tmp/bin:/usr/bin:/bin" TARIBOY_BASE_DIR="$tmp/base" \
        TARIBOY_RUNTIME_DIR="$tmp/run" TARIBOY_SHELL_ENV=1 "$tmp/bin/tariboy" "$@"
}
test "$(cli --json version | python3 -c 'import json,sys; print(json.load(sys.stdin)["version"])')" = "$version"
test "$(cli --version)" = "$(cli version)"
test "$("$tmp/bin/tariboyd" --version)" = "$(cli version)"
test ! -e "$tmp/base"
trap 'cli daemon stop && rm -rf "$tmp"' EXIT
cli daemon start
test "$(cli --json agent list)" = '[]'
test "$(cli --json module list)" = '[]'
cli daemon stop
trap 'rm -rf "$tmp"' EXIT
