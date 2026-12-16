#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCAN_TEST_DIR="$(mktemp -d)"
SCAN_BIN="$SCAN_TEST_DIR/bin"

cleanup() {
  rm -rf "$SCAN_TEST_DIR/server"
  rm -f "$SCAN_TEST_DIR/plain/metadata" "$SCAN_TEST_DIR/binary/payload" "$SCAN_BIN/grep"
  rmdir "$SCAN_TEST_DIR/plain" "$SCAN_TEST_DIR/binary" "$SCAN_BIN" "$SCAN_TEST_DIR" 2>/dev/null || true
}
trap cleanup EXIT

if grep -Fq 'desktop-smoke.sh' "$ROOT/scripts/package-alpha.sh"; then
  echo "FAIL: alpha packaging must not run desktop-smoke.sh" >&2
  exit 1
fi

if grep -Eq 'qemu|TARIBOY_LINUX_AMD64_RUNNER|run_linux_version' \
  "$ROOT/.github/workflows/desktop-release.yml" "$ROOT/scripts/check-alpha-artifacts.sh"; then
  echo "FAIL: macOS release verification must not require Linux execution" >&2
  exit 1
fi

eval "$(awk '
  /^scan_secrets\(\) \{$/ { capture = 1 }
  capture {
    print
    if ($0 ~ /\{$/) depth++
    if ($0 ~ /^[[:space:]]*}[[:space:]]*$/) depth--
    if (depth == 0) exit
  }
' "$ROOT/scripts/check-alpha-artifacts.sh")"

mkdir "$SCAN_TEST_DIR/plain" "$SCAN_TEST_DIR/binary" "$SCAN_BIN"
ln -s "$(command -v grep)" "$SCAN_BIN/grep"
printf 'ghp_12345678901234567890\n' > "$SCAN_TEST_DIR/plain/metadata"
printf '\0sk-tariboy-bad_requestbad_archivebad_composeTyped\0' > "$SCAN_TEST_DIR/binary/payload"

(PATH="$SCAN_BIN"; scan_secrets "$SCAN_TEST_DIR/plain") >/dev/null || {
  echo "FAIL: secret scan must reject plaintext credentials" >&2
  exit 1
}
if (PATH="$SCAN_BIN"; scan_secrets "$SCAN_TEST_DIR/binary"); then
  echo "FAIL: secret scan must ignore compiled binary lookalikes" >&2
  exit 1
fi

echo "OK: alpha packaging does not run the desktop smoke suite"

# Exercise the exact server payload checks without a DMG or foreign executables.
eval "$(sed -n '/^SERVER_PAYLOAD=/p; /^check_checksums() {$/,/^}$/p; /^check_server_archive() {$/,/^}$/p' "$ROOT/scripts/check-alpha-artifacts.sh")"
VERSION=test
fixture="$SCAN_TEST_DIR/server"
mkdir "$fixture"
(
  cd "$fixture"
  expected="tariboyd tariboy tariboy-tasks tariboy-module-tasks tariboy-mail tariboy-scripts tariboy-module-scripts tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-shim tariboy-module-telegram tbox"
  for name in $expected; do
    echo "$name" >"$name"
    chmod 0755 "$name"
  done
  echo "$VERSION" >VERSION
  cp "$ROOT/desktop/src-tauri/src/remote-install.sh" .
  chmod 0755 remote-install.sh
  shasum -a 256 $expected >SHA256SUMS
  archive() {
    rm -rf unpacked
    mkdir unpacked
    COPYFILE_DISABLE=1 tar -czf fixture.tar.gz $expected VERSION SHA256SUMS remote-install.sh "$@"
  }
  archive
  check_server_archive fixture.tar.gz unpacked
  reject_archive() {
    if check_server_archive fixture.tar.gz unpacked >/dev/null 2>&1; then
      echo "FAIL: archive accepted $1" >&2
      exit 1
    fi
  }
  archive tariboy-tasks
  reject_archive "duplicate members"
  for module in tariboy-module-tasks tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-module-telegram; do
    chmod 0644 "$module"
    archive
    reject_archive "non-executable $module"
    chmod 0755 "$module"
  done
  echo "changed" >>remote-install.sh
  archive
  reject_archive "a different installer"
  cp "$ROOT/desktop/src-tauri/src/remote-install.sh" .
  chmod 0755 remote-install.sh
  for module in tariboy-module-tasks tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-module-telegram; do
    shasum -a 256 $expected | sed "/ $module\$/d" >SHA256SUMS
    archive
    reject_archive "a missing checksum for $module"
  done

  shasum -a 256 VERSION >SHA256SUMS
  if check_checksums VERSION fixture.tar.gz; then
    echo "FAIL: release checksums omitted a server archive" >&2
    exit 1
  fi
)
echo "OK: server archive layout and checksums"
