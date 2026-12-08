#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
home="$tmp/home"
tools="$tmp/tools"
prefix="$tmp/prefix"
mkdir -p "$home/.local/lib/tariboy/old" "$home/.local/bin" "$tools"

cat >"$tools/go" <<'SH'
#!/bin/sh
set -eu
if test "${1-}" = run; then exit 0; fi
output=
while test "$#" -gt 0; do
  if test "$1" = -o; then output=$2; shift 2; continue; fi
  shift
done
test -n "$output"
version=$(sed -n 's/^const Version = "\(.*\)"$/\1/p' internal/version/version.go)
mkdir -p "$(dirname "$output")"
printf '#!/bin/sh\nprintf '\''%%s\\n'\'' '\''%s'\''\n' "$version" >"$output"
chmod 0755 "$output"
SH
chmod 0755 "$tools/go"

cat >"$tools/mv" <<'SH'
#!/bin/sh
if test "${TARIBOY_TEST_FAIL_MV_TO-}" = "${2-}"; then exit 1; fi
exec /bin/mv "$@"
SH
chmod 0755 "$tools/mv"

if ! command -v flock >/dev/null 2>&1; then
  cat >"$tools/flock" <<'SH'
#!/bin/sh
test "${1-}" != -w || shift 2
exit 0
SH
  chmod 0755 "$tools/flock"
fi

if ! command -v sha256sum >/dev/null 2>&1; then
  cat >"$tools/sha256sum" <<'SH'
#!/bin/sh
exec shasum -a 256 "$@"
SH
  chmod 0755 "$tools/sha256sum"
fi

export PATH="$tools:$PATH"

binaries=(tariboyd tariboy tariboy-shim tariboy-store tariboy-plugin-telegram tariboy-tasks tariboy-mail tariboy-scripts tariboy-module-scripts tbox)
links=(
  tariboyd:tariboyd
  tariboy:tariboy
  tariboy-tasks:tariboy-tasks
  ttasks:tariboy-tasks
  tariboy-mail:tariboy-mail
  tmail:tariboy-mail
  tariboy-scripts:tariboy-scripts
  tscripts:tariboy-scripts
  tbox:tbox
  tariboy-shim:tariboy-shim
  tariboy-plugin-telegram:tariboy-plugin-telegram
  tariboy-store:tariboy-store
)

seed_old() {
  rm -rf -- "$home/.local"
  mkdir -p "$home/.local/lib/tariboy/old" "$home/.local/bin"
  for name in "${binaries[@]}"; do
    printf 'old\n' >"$home/.local/lib/tariboy/old/$name"
  done
  for pair in "${links[@]}"; do
    name=${pair%%:*}
    source=${pair#*:}
    ln -s "$home/.local/lib/tariboy/old/$source" "$home/.local/bin/$name"
  done
}

install_server() {
  HOME="$home" PATH="$tools:$PATH" make --no-print-directory -C "$ROOT" \
    GO="$tools/go" BINDIR="$tmp/build" server-install
}

install_ordinary() {
  HOME="$home" PATH="$tools:$PATH" make --no-print-directory -C "$ROOT" \
    GO="$tools/go" BINDIR="$tmp/build" PREFIX="$prefix" install
}

assert_old_links() {
  for pair in "${links[@]}"; do
    name=${pair%%:*}
    source=${pair#*:}
    test "$(readlink "$home/.local/bin/$name")" = "$home/.local/lib/tariboy/old/$source"
  done
}

assert_old_links_except_ttasks() {
  for pair in "${links[@]}"; do
    name=${pair%%:*}
    source=${pair#*:}
    test "$name" = ttasks || test "$(readlink "$home/.local/bin/$name")" = "$home/.local/lib/tariboy/old/$source"
  done
}

version=$(sed -n 's/^const Version = "\(.*\)"$/\1/p' "$ROOT/internal/version/version.go")

mkdir -p "$prefix/bin" "$tmp/foreign-ttasks"
ln -s "$tmp/foreign-ttasks" "$prefix/bin/ttasks"
install_ordinary
test "$(readlink "$prefix/bin/ttasks")" = tariboy-tasks
# tbox is a regular payload with no alias: installed as a file, never a link.
test -f "$prefix/bin/tbox" && test ! -L "$prefix/bin/tbox"
test "$("$prefix/bin/tbox" --version)" = "$version"
test ! -e "$tmp/foreign-ttasks/tariboy-tasks"
# The scripts module is a file beside tariboyd with no link; install puts it
# there and uninstall removes it with the rest.
test -x "$prefix/bin/tariboy-module-scripts" && test ! -L "$prefix/bin/tariboy-module-scripts"
echo "before uninstall: $(ls "$prefix/bin" | tr '\n' ' ')"
HOME="$home" make --no-print-directory -C "$ROOT" PREFIX="$prefix" uninstall >/dev/null
echo "after uninstall: $(ls "$prefix/bin" | tr '\n' ' ')"
test -z "$(ls -A "$prefix/bin")"

seed_old
install_server

for pair in "${links[@]}"; do
  name=${pair%%:*}
  source=${pair#*:}
  expected="$home/.local/lib/tariboy/$version/$source"
  test "$(readlink "$home/.local/bin/$name")" = "$expected"
  test "$("$home/.local/bin/$name" --version)" = "$version"
done
test "$(cat "$home/.local/lib/tariboy/old/tariboy")" = old
test -f "$home/.local/lib/tariboy/$version/tariboy-tasks"
test ! -e "$home/.local/lib/tariboy/$version/ttasks"
test -f "$home/.local/lib/tariboy/$version/tariboy-mail"
test ! -e "$home/.local/lib/tariboy/$version/tmail"
test -f "$home/.local/lib/tariboy/$version/tariboy-scripts"
test ! -e "$home/.local/lib/tariboy/$version/tscripts"
test -f "$home/.local/lib/tariboy/$version/tbox"
grep -q ' tbox$' "$home/.local/lib/tariboy/$version/SHA256SUMS"
# The scripts module is a payload file beside tariboyd, covered by the
# checksums, and has no link: it is not a user command.
test -f "$home/.local/lib/tariboy/$version/tariboy-module-scripts"
test -x "$home/.local/lib/tariboy/$version/tariboy-module-scripts"
grep -q ' tariboy-module-scripts$' "$home/.local/lib/tariboy/$version/SHA256SUMS"
test ! -e "$home/.local/bin/tariboy-module-scripts" && test ! -L "$home/.local/bin/tariboy-module-scripts"

# A pre-Tasks release has neither the Tasks, the mail, the scripts nor the tbox
# payload nor their aliases. Reactivation removes the newer managed names, and
# selecting the new release again restores them.
old_release="$home/.local/lib/tariboy/old"
rm "$old_release/tariboy-tasks" "$old_release/tariboy-mail" "$old_release/tariboy-scripts" "$old_release/tariboy-module-scripts" "$old_release/tbox"
printf 'old\n' >"$old_release/VERSION"
(cd "$old_release" && sha256sum tariboyd tariboy tariboy-shim tariboy-store tariboy-plugin-telegram >SHA256SUMS)
if HOME="$home" PATH="$tools:$PATH" TARIBOY_TEST_FAIL_MV_TO="$home/.local/bin/tariboy-shim" \
  sh "$ROOT/desktop/src-tauri/src/remote-install.sh" old .stage-rollback-fail activate "$version"; then
  echo "forced pre-Tasks activation failure was accepted" >&2
  exit 1
fi
for pair in "${links[@]}"; do
  test "$(readlink "$home/.local/bin/${pair%%:*}")" = "$home/.local/lib/tariboy/$version/${pair#*:}"
done
HOME="$home" sh "$ROOT/desktop/src-tauri/src/remote-install.sh" old .stage-rollback activate "$version"
for name in tariboy-tasks ttasks tariboy-mail tmail tariboy-scripts tscripts tbox; do
  if test -e "$home/.local/bin/$name" || test -L "$home/.local/bin/$name"; then
    echo "pre-Tasks activation left a Tasks link: $name" >&2
    exit 1
  fi
done
for name in tariboyd tariboy tariboy-shim tariboy-store tariboy-plugin-telegram; do
  test "$(readlink "$home/.local/bin/$name")" = "$old_release/$name"
done
HOME="$home" sh "$ROOT/desktop/src-tauri/src/remote-install.sh" "$version" .stage-reactivate activate old
test "$("$home/.local/bin/ttasks" --version)" = "$version"
test "$("$home/.local/bin/tmail" --version)" = "$version"
test "$("$home/.local/bin/tscripts" --version)" = "$version"
test "$("$home/.local/bin/tbox" --version)" = "$version"

# An incomplete checksum list must not allow absent mandatory payloads.
rm "$old_release/tariboy-shim"
(cd "$old_release" && sha256sum tariboyd tariboy tariboy-store tariboy-plugin-telegram >SHA256SUMS)
if HOME="$home" sh "$ROOT/desktop/src-tauri/src/remote-install.sh" old .stage-incomplete activate "$version"; then
  echo "activation accepted an incomplete release" >&2
  exit 1
fi
for pair in "${links[@]}"; do
  test "$(readlink "$home/.local/bin/${pair%%:*}")" = "$home/.local/lib/tariboy/$version/${pair#*:}"
done

seed_old
rm "$home/.local/bin/ttasks"
printf 'foreign\n' >"$home/.local/bin/ttasks"
if install_server; then
  echo "foreign ttasks regular file was accepted" >&2
  exit 1
fi
assert_old_links_except_ttasks
test "$(cat "$home/.local/bin/ttasks")" = foreign

seed_old
rm "$home/.local/bin/ttasks"
printf 'foreign\n' >"$home/.local/lib/tariboy/old/ttasks"
ln -s "$home/.local/lib/tariboy/old/ttasks" "$home/.local/bin/ttasks"
if install_server; then
  echo "foreign ttasks symlink was accepted" >&2
  exit 1
fi
assert_old_links_except_ttasks
test "$(readlink "$home/.local/bin/ttasks")" = "$home/.local/lib/tariboy/old/ttasks"

seed_old
if TARIBOY_TEST_FAIL_MV_TO="$home/.local/bin/ttasks" install_server; then
  echo "forced ttasks switch failure was accepted" >&2
  exit 1
fi
assert_old_links

echo "server install contract passed"
