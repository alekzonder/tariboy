#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
home="$tmp/home"
tools="$tmp/tools"
prefix="$tmp/test prefix"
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

binaries=(tariboyd tariboy tariboy-shim tariboy-store tariboy-module-telegram tariboy-tasks tariboy-mail tariboy-scripts tariboy-module-scripts tariboy-module-tasks tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tbox)
links=(
  tariboyd:tariboyd
  tariboy:tariboy
  tariboy-mail:tariboy-mail
  tmail:tariboy-mail
  tbox:tbox
  tariboy-shim:tariboy-shim
  tariboy-store:tariboy-store
)

seed_old() {
  rm -rf -- "$home/.local"
  mkdir -p "$home/.local/lib/tariboy/old" "$home/.local/bin"
  for name in "${binaries[@]}"; do
    printf 'old\n' >"$home/.local/lib/tariboy/old/$name"
    chmod 0755 "$home/.local/lib/tariboy/old/$name"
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
  local pair name source
  for pair in "${links[@]}"; do
    name=${pair%%:*}
    source=${pair#*:}
    test "$(readlink "$home/.local/bin/$name")" = "$home/.local/lib/tariboy/old/$source"
  done
}

assert_old_links_except_tmail() {
  for pair in "${links[@]}"; do
    name=${pair%%:*}
    source=${pair#*:}
    test "$name" = tmail || test "$(readlink "$home/.local/bin/$name")" = "$home/.local/lib/tariboy/old/$source"
  done
}

version=$(sed -n 's/^const Version = "\(.*\)"$/\1/p' "$ROOT/internal/version/version.go")

root="$home/.local/lib/tariboy"
installer="$ROOT/desktop/src-tauri/src/remote-install.sh"

# Reuse and activation must validate the published directory itself, even
# after the installer has checked and published a complete staging directory.
check_incomplete() {
  local mode=$1 name=$2 damage=$3 dir="$root/.stage-test"
  local args=(candidate .stage-test stage)
  rm -rf "$dir" "$root/candidate"
  if test "$mode" != stage; then
    if test "$mode" = reuse; then
      cp -R "$tmp/staged" "$dir"
      args=(candidate .stage-test install)
    else
      args=(candidate .stage-test activate old)
    fi
    dir="$root/candidate"
  fi
  cp -R "$tmp/staged" "$dir"
  case "$damage" in
    checksum|both)
      sed "/ $name\$/d" "$dir/SHA256SUMS" >"$dir/short"
      mv "$dir/short" "$dir/SHA256SUMS"
      if test "$damage" = both; then rm "$dir/$name"; fi ;;
    missing) rm "$dir/$name" ;;
    empty)
      : >"$dir/$name"
      (cd "$dir" && sha256sum "${binaries[@]}" >SHA256SUMS) ;;
    corrupt) echo bad >"$dir/$name" ;;
    permissions) chmod 0644 "$dir/$name" ;;
    symlink) rm "$dir/$name"; ln -s "$root/old/$name" "$dir/$name" ;;
  esac
  if HOME="$home" sh "$installer" "${args[@]}" >/dev/null 2>&1; then
    echo "$mode accepted invalid $name ($damage)" >&2
    exit 1
  fi
  if test "$mode" = stage; then test ! -e "$root/candidate"; fi
  assert_old_links
}

seed_old
cp -R "$root/old" "$root/.stage-test"
echo candidate >"$root/.stage-test/VERSION"
(cd "$root/.stage-test" && sha256sum "${binaries[@]}" >SHA256SUMS)
HOME="$home" sh "$installer" candidate .stage-test stage
assert_old_links
cp -R "$root/candidate" "$root/.stage-reuse"
HOME="$home" sh "$installer" candidate .stage-reuse stage
test ! -e "$root/.stage-reuse"
assert_old_links
mv "$root/candidate" "$tmp/staged"
for mode in stage reuse activate; do
  for name in tariboy-module-tasks tariboy-tasks tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-module-telegram; do
    for damage in checksum both missing empty corrupt symlink permissions; do
      # New staging files get executable permissions before publication.
      if test "$mode" = stage && test "$damage" = permissions; then continue; fi
      check_incomplete "$mode" "$name" "$damage"
    done
  done
done

# A pre-existing private directory belongs to another installation.
payload="$prefix/libexec/tariboy"
mkdir -p "$payload"
printf 'foreign\n' >"$payload/tariboyd"
for marker in missing symlink; do
  if test "$marker" = symlink; then ln -s "$payload/tariboyd" "$payload/.make-install"; fi
  if install_ordinary; then echo "accepted $marker ownership marker" >&2; exit 1; fi
  HOME="$home" make --no-print-directory -C "$ROOT" PREFIX="$prefix" uninstall >/dev/null
  test "$(cat "$payload/tariboyd")" = foreign
done
test -L "$payload/.make-install"
mv "$payload" "$tmp/foreign-payload"

# Check every destination before copying or removing any binary.
mkdir "$payload" "$tmp/external"
touch "$payload/.make-install"
printf 'original\n' >"$payload/tariboyd"
printf 'foreign\n' >"$tmp/external/tbox"
for type in symlink directory; do
  if test "$type" = symlink; then
    ln -s "$tmp/external" "$payload/tbox"
  else
    mkdir "$payload/tbox"
  fi
  if install_ordinary; then echo "accepted $type destination" >&2; exit 1; fi
  if HOME="$home" make --no-print-directory -C "$ROOT" PREFIX="$prefix" uninstall; then exit 1; fi
  test "$(cat "$tmp/external/tbox")" = foreign
  test "$(cat "$payload/tariboyd")" = original
  test ! -L "$prefix/bin/tariboyd"
  if test "$type" = symlink; then
    test "$(readlink "$payload/tbox")" = "$tmp/external"
    rm "$payload/tbox"
  else
    rmdir "$payload/tbox"
  fi
done
mv "$payload" "$tmp/invalid-payload"

# An earlier copy failure must reach make even if subsequent copies would work.
cat >"$tools/install" <<'SH'
#!/bin/sh
if test "${3##*/}" = "$FAIL_INSTALL"; then exit 1; fi
exec /usr/bin/install "$@"
SH
chmod 0755 "$tools/install"
for name in tariboy-module-tasks tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-module-telegram; do
  if FAIL_INSTALL="$name" install_ordinary >/dev/null 2>&1; then
    echo "plain install ignored a failed copy of $name" >&2
    exit 1
  fi
  if FAIL_INSTALL="$name" install_server >/dev/null 2>&1; then
    echo "server install ignored a failed copy of $name" >&2
    exit 1
  fi
  assert_old_links
done
rm "$tools/install"
test ! -L "$prefix/bin/ttasks"

mkdir -p "$prefix/bin"
printf 'foreign\n' >"$prefix/bin/tmail"
if install_ordinary; then exit 1; fi
test "$(cat "$prefix/bin/tmail")" = foreign
test ! -e "$prefix/bin/tariboyd"
rm "$prefix/bin/tmail"
install_ordinary
test "$(ls -A "$prefix/bin" | wc -l)" -eq "${#links[@]}"
for pair in "${links[@]}"; do
  test "$(readlink "$prefix/bin/${pair%%:*}")" = "$payload/${pair#*:}"
done
for name in "${binaries[@]}"; do
  test -x "$payload/$name"
  test ! -L "$payload/$name"
done
ln -s "$tmp/foreign-ttasks" "$prefix/bin/ttasks"
printf 'foreign\n' >"$prefix/bin/tariboy-scripts"
install_ordinary
rm "$prefix/bin/tbox"
ln -s "$tmp/other" "$prefix/bin/tbox"
if install_ordinary; then exit 1; fi
HOME="$home" make --no-print-directory -C "$ROOT" PREFIX="$prefix" uninstall >/dev/null
test "$(readlink "$prefix/bin/ttasks")" = "$tmp/foreign-ttasks"
test "$(readlink "$prefix/bin/tbox")" = "$tmp/other"
test "$(cat "$prefix/bin/tariboy-scripts")" = foreign
test "$(ls -A "$prefix/bin" | wc -l)" -eq 3
for name in "${binaries[@]}"; do test ! -e "$payload/$name"; done

seed_old
install_server
test "$(ls -A "$home/.local/bin" | wc -l)" -eq "${#links[@]}"

for pair in "${links[@]}"; do
  name=${pair%%:*}
  source=${pair#*:}
  expected="$home/.local/lib/tariboy/$version/$source"
  test "$(readlink "$home/.local/bin/$name")" = "$expected"
  test "$("$home/.local/bin/$name" --version)" = "$version"
done
test "$(cat "$home/.local/lib/tariboy/old/tariboy")" = old
for name in "${binaries[@]}"; do
  test -f "$root/$version/$name"
  test -x "$root/$version/$name"
  test "$("$root/$version/$name" --version)" = "$version"
  test ! -L "$root/$version/$name"
  grep -q " $name$" "$root/$version/SHA256SUMS"
done
for name in ttasks tmail tscripts; do
  test ! -e "$root/$version/$name"
  test ! -L "$root/$version/$name"
done
for name in tariboy-module-scripts tariboy-module-tasks tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-module-telegram; do
  test ! -e "$home/.local/bin/$name"
  test ! -L "$home/.local/bin/$name"
done

# These rollback fixtures cover only variants of the current release layout.
# Only explicit rollback can restore a variant missing optional module binaries.
old_release="$home/.local/lib/tariboy/old"
printf 'old\n' >"$old_release/VERSION"
for module in groups scheduler compose stores assessments; do
  rm "$old_release/tariboy-module-$module"
  (cd "$old_release" && sha256sum tariboy* tbox >SHA256SUMS)
  if HOME="$home" sh "$installer" old ".stage-before-$module" activate "$version"; then
    echo "automatic recovery accepted a release without $module" >&2
    exit 1
  fi
  test "$(readlink "$home/.local/bin/tariboyd")" = "$root/$version/tariboyd"
  HOME="$home" sh "$installer" old ".stage-before-$module" rollback "$version"
  assert_old_links
  HOME="$home" sh "$installer" "$version" .stage-reactivate activate old
done

# This variant also omits Tasks, mail, scripts and tbox payloads.
# Reactivation removes their aliases and selecting the new release restores them.
rm "$old_release/tariboy-module-tasks" "$old_release/tariboy-tasks" "$old_release/tariboy-mail" "$old_release/tariboy-scripts" "$old_release/tariboy-module-scripts" "$old_release/tbox"
(cd "$old_release" && sha256sum tariboyd tariboy tariboy-shim tariboy-store tariboy-module-telegram >SHA256SUMS)
if HOME="$home" PATH="$tools:$PATH" TARIBOY_TEST_FAIL_MV_TO="$home/.local/bin/tariboy-shim" \
  sh "$installer" old .stage-rollback-fail rollback "$version"; then
  echo "forced pre-Tasks rollback failure was accepted" >&2
  exit 1
fi
for pair in "${links[@]}"; do
  test "$(readlink "$home/.local/bin/${pair%%:*}")" = "$home/.local/lib/tariboy/$version/${pair#*:}"
done
HOME="$home" sh "$installer" old .stage-rollback rollback "$version"
for name in tariboy-tasks ttasks tariboy-mail tmail tariboy-scripts tscripts tbox; do
  if test -e "$home/.local/bin/$name" || test -L "$home/.local/bin/$name"; then
    echo "pre-Tasks rollback left a Tasks link: $name" >&2
    exit 1
  fi
done
for name in tariboyd tariboy tariboy-shim tariboy-store; do
  test "$(readlink "$home/.local/bin/$name")" = "$old_release/$name"
done
HOME="$home" sh "$installer" "$version" .stage-reactivate activate old
test "$("$home/.local/bin/tmail" --version)" = "$version"
test "$("$home/.local/bin/tbox" --version)" = "$version"

# An incomplete checksum list must not allow absent mandatory payloads.
rm "$old_release/tariboy-shim"
(cd "$old_release" && sha256sum tariboyd tariboy tariboy-store tariboy-module-telegram >SHA256SUMS)
if HOME="$home" sh "$installer" old .stage-incomplete rollback "$version"; then
  echo "rollback accepted an incomplete release" >&2
  exit 1
fi
for pair in "${links[@]}"; do
  test "$(readlink "$home/.local/bin/${pair%%:*}")" = "$home/.local/lib/tariboy/$version/${pair#*:}"
done

seed_old
printf 'foreign\n' >"$home/.local/bin/ttasks"
ln -s "$tmp/other" "$home/.local/bin/tscripts"
install_server
test "$(cat "$home/.local/bin/ttasks")" = foreign
test "$(readlink "$home/.local/bin/tscripts")" = "$tmp/other"

seed_old
rm "$home/.local/bin/tmail"
printf 'foreign\n' >"$home/.local/bin/tmail"
if install_server; then
  echo "foreign tmail regular file was accepted" >&2
  exit 1
fi
assert_old_links_except_tmail
test "$(cat "$home/.local/bin/tmail")" = foreign

seed_old
rm "$home/.local/bin/tmail"
printf 'foreign\n' >"$home/.local/lib/tariboy/old/tmail"
ln -s "$home/.local/lib/tariboy/old/tmail" "$home/.local/bin/tmail"
if install_server; then
  echo "foreign tmail symlink was accepted" >&2
  exit 1
fi
assert_old_links_except_tmail
test "$(readlink "$home/.local/bin/tmail")" = "$home/.local/lib/tariboy/old/tmail"

seed_old
if TARIBOY_TEST_FAIL_MV_TO="$home/.local/bin/tmail" install_server; then
  echo "forced tmail switch failure was accepted" >&2
  exit 1
fi
assert_old_links

echo "server install contract passed"
