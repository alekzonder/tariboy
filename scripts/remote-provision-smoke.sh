#!/bin/sh
set -eu

: "${TARIBOY_SSH_TEST_HOST:?set TARIBOY_SSH_TEST_HOST to a disposable Linux x86_64 SSH target}"

case "$TARIBOY_SSH_TEST_HOST" in
  -*|*[!A-Za-z0-9._@-]*) echo "unsafe TARIBOY_SSH_TEST_HOST" >&2; exit 64 ;;
esac

version=$(sed -n 's/^const Version = "\(.*\)"$/\1/p; s/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)
test -n "$version"
stamp="$(date +%s)-$$"
remote_root="/tmp/tariboy-provision-smoke-$stamp"
remote_home="$remote_root/home"
remote_base="$remote_root/base"
remote_runtime="$remote_root/runtime"
staging=".stage-smoke-$stamp"
remote_stage="$remote_home/.local/lib/tariboy/$staging"
remote_release="$remote_home/.local/lib/tariboy/$version"
remote_port=$((20000 + ($$ % 20000)))

test -n "$remote_base"
test -n "$remote_runtime"
case "$remote_base:$remote_runtime" in
  /tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*) ;;
  *) echo "refusing unsafe isolated directories" >&2; exit 64 ;;
esac

cleanup() {
  ssh "$TARIBOY_SSH_TEST_HOST" sh -s -- "$remote_root" "$remote_home" "$remote_base" "$remote_runtime" <<'REMOTE' || true
set -eu
root=$1
home=$2
base=$3
runtime=$4
unset TARIBOY_DAEMON_SOCKET TARIBOY_TOOLS_SOCKET TARIBOY_DAEMON_BIN
export TARIBOY_NO_AUTOSTART=1 TARIBOY_ONBOARDING=off
case "$root:$home:$base:$runtime" in
  /tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*) ;;
  *) exit 64 ;;
esac
if test -x "$home/.local/bin/tariboy"; then
  HOME=$home TARIBOY_BASE_DIR=$base TARIBOY_RUNTIME_DIR=$runtime \
    "$home/.local/bin/tariboy" daemon stop >/dev/null 2>&1 || true
fi
rm -rf "$root"
REMOTE
}
trap cleanup EXIT HUP INT TERM

# The server archive from `make server-archives`, the payload a release publishes.
archive="tariboy_${version}_linux-x86_64.tar.gz"
test -f "dist/server-archives/$version/$archive"

ssh "$TARIBOY_SSH_TEST_HOST" mkdir -p "$remote_stage"
scp "dist/server-archives/$version/$archive" "$TARIBOY_SSH_TEST_HOST:$remote_stage/"
ssh "$TARIBOY_SSH_TEST_HOST" sh -s -- "$remote_stage" "$archive" <<'REMOTE'
set -eu
tar -xzf "$1/$2" -C "$1"
rm -f "$1/$2"
REMOTE

ssh "$TARIBOY_SSH_TEST_HOST" sh -s -- \
  "$remote_root" "$remote_home" "$remote_base" "$remote_runtime" "$remote_stage" \
  "$remote_release" "$version" "$staging" "$remote_port" <<'REMOTE'
set -eu
root=$1
home=$2
base=$3
runtime=$4
unset TARIBOY_DAEMON_SOCKET TARIBOY_TOOLS_SOCKET TARIBOY_DAEMON_BIN
export TARIBOY_NO_AUTOSTART=1 TARIBOY_ONBOARDING=off
stage=$5
release=$6
version=$7
staging=$8
port=$9
case "$root:$home:$base:$runtime:$stage:$release" in
  /tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*:/tmp/tariboy-provision-smoke-*) ;;
  *) exit 64 ;;
esac
HOME=$home sh "$stage/remote-install.sh" "$version" "$staging"
test -d "$release"
for name in tariboyd tariboy tariboy-tasks tariboy-mail tariboy-scripts tariboy-shim tariboy-plugin-telegram tbox; do
  test "$("$release/$name" --version)" = "$version"
done
for name in tariboyd tariboy tariboy-mail tariboy-shim tbox; do
  test "$(readlink "$home/.local/bin/$name")" = "$release/$name"
done
test "$(readlink "$home/.local/bin/tmail")" = "$release/tariboy-mail"
test "$("$home/.local/bin/tmail" --version)" = "$version"
test "$(ls -A "$home/.local/bin" | wc -l)" -eq 6
# Module executables are discovered beside the daemon and have no CLI link.
for name in tariboy-module-tasks tariboy-module-scripts tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups; do
  test "$("$release/$name" --version)" = "$version"
done
test ! -e "$release/ttasks"
test ! -L "$release/ttasks"
mkdir -p "$base" "$runtime"
command -v timeout >/dev/null
export HOME=$home TARIBOY_BASE_DIR=$base TARIBOY_RUNTIME_DIR=$runtime
export TARIBOY_HTTP_ADDR="127.0.0.1:$port"
"$home/.local/bin/tariboy" daemon start >"$root/daemon.log"
i=0
while test "$i" -lt 100; do
  if "$home/.local/bin/tariboy" daemon status --json >"$root/status.json" 2>/dev/null; then
    break
  fi
  i=$((i + 1))
  sleep 0.1
done
grep -F "\"version\":\"$version\"" "$root/status.json"
grep -F "\"http_addr\":\"127.0.0.1:$port\"" "$root/status.json"
# Daemon status may be ready while Tasks is still starting.
deadline=$(( $(date +%s) + 15 ))
until timeout 2 "$home/.local/bin/tariboy" tasks list --limit 1 --json >/dev/null 2>&1; do
  test "$(date +%s)" -lt "$deadline" || { echo "installed tariboy tasks could not read Tasks" >&2; exit 1; }
  sleep 0.1
done
REMOTE

echo "remote provision smoke passed on $TARIBOY_SSH_TEST_HOST"
