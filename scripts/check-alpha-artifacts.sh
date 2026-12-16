#!/usr/bin/env bash
# Verify a static Tariboy internal-alpha directory before publication.
set -euo pipefail
trap 'echo "FAIL: command failed at ${BASH_SOURCE[0]}:${LINENO}" >&2' ERR

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="$(sed -n 's/^const Version = "\(.*\)"$/\1/p' "$ROOT/internal/version/version.go")"
NUMERIC_VERSION="${VERSION%%-*}"
RELEASE_VERSION_FILE="$ROOT/scripts/release-version.txt"
[ -s "$RELEASE_VERSION_FILE" ] || {
  echo "FAIL: declared release version is missing or empty: $RELEASE_VERSION_FILE" >&2
  exit 1
}
EXPECTED_VERSION="$(cat "$RELEASE_VERSION_FILE")"
EXPECTED_NUMERIC_VERSION="${EXPECTED_VERSION%%-*}"
RELEASE_DIR="${1:-}"
EXPECTED_DMG="Tariboy_${VERSION}_aarch64.dmg"
SERVER_PLATFORMS="linux-x86_64 linux-aarch64 darwin-arm64"
EXPECTED_SERVER_ARCHIVES=""
for platform in $SERVER_PLATFORMS; do
  archive="tariboy_${VERSION}_${platform}.tar.gz"
  EXPECTED_SERVER_ARCHIVES="$EXPECTED_SERVER_ARCHIVES $archive"
done
SERVER_PAYLOAD="tariboyd tariboy tariboy-tasks tariboy-module-tasks tariboy-mail tariboy-scripts tariboy-module-scripts tariboy-module-assessments tariboy-module-stores tariboy-module-compose tariboy-module-scheduler tariboy-module-groups tariboy-shim tariboy-module-telegram tbox"
MOUNT=""
STRING_DUMP=""
ARCHIVE_DIR=""

cleanup() {
  [ -z "$ARCHIVE_DIR" ] || [ ! -d "$ARCHIVE_DIR" ] || rm -rf "$ARCHIVE_DIR"
  if [ -n "$MOUNT" ]; then
    mounts="$(mount 2>/dev/null || true)"
    if grep -F " on $MOUNT " <<<"$mounts" >/dev/null; then
      hdiutil detach "$MOUNT" -quiet || true
    fi
  fi
  [ -z "$MOUNT" ] || [ ! -d "$MOUNT" ] || rmdir "$MOUNT" 2>/dev/null || true
  [ -z "$STRING_DUMP" ] || [ ! -f "$STRING_DUMP" ] || rm -f "$STRING_DUMP"
}
trap cleanup EXIT

# elf_format names the `file` description every binary of a bundled set matches.
elf_format() {
  case "$1" in
    darwin-arm64) echo "Mach-O 64-bit.*arm64" ;;
    linux-x86_64) echo "ELF 64-bit.*x86-64" ;;
    linux-aarch64) echo "ELF 64-bit.*ARM aarch64" ;;
    *) echo "FAIL: unknown bundled platform: $1" >&2; exit 1 ;;
  esac
}

binary_contains() {
  strings "$1" > "$STRING_DUMP"
  grep -F "$2" "$STRING_DUMP" >/dev/null
}

# Verify the complete file set, including files omitted from the manifest.
check_checksums() {
  shasum -a 256 "$@" | LC_ALL=C sort | cmp -s - <(LC_ALL=C sort SHA256SUMS)
}

# Inspect the archive before extraction can hide duplicate or linked entries.
check_server_archive() {
  local archive=$1 unpacked=$2
  python3 - "$archive" "$unpacked" $SERVER_PAYLOAD <<'PY' || return 1
import sys
import tarfile

archive, destination, *binaries = sys.argv[1:]
required = set(binaries + ["VERSION", "SHA256SUMS", "remote-install.sh"])
with tarfile.open(archive, "r:gz") as payload:
    for member in payload:
        if not member.isfile() or member.name not in required:
            raise SystemExit(f"FAIL: unexpected {archive} member {member.name!r}")
        required.remove(member.name)
        if member.name in binaries + ["remote-install.sh"] and not member.mode & 0o100:
            raise SystemExit(f"FAIL: {archive} member is not executable: {member.name}")
        payload.extract(member, destination)
if required:
    raise SystemExit(f"FAIL: missing {archive} members: {sorted(required)}")
PY
  printf '%s\n' "$VERSION" | cmp -s - "$unpacked/VERSION" || {
    echo "FAIL: $archive VERSION does not equal $VERSION" >&2
    return 1
  }
  (cd "$unpacked" && check_checksums $SERVER_PAYLOAD) || {
    echo "FAIL: $archive checksums are incomplete or incorrect" >&2
    return 1
  }
  cmp -s "$unpacked/remote-install.sh" "$ROOT/desktop/src-tauri/src/remote-install.sh" || {
    echo "FAIL: $archive installer differs from the repository installer" >&2
    return 1
  }
}

scan_old_version() {
  local status
  if rg -a -uuu -F -n "0.9.0-dev" "$@"; then
    return 0
  else
    status=$?
  fi
  [ "$status" -eq 1 ] || {
    echo "FAIL: stale-version scan could not read the release" >&2
    exit 1
  }
  return 1
}

scan_secrets() {
  local status
  if grep -IrnE \
    -e '-----BEGIN (OPENSSH |RSA |EC |DSA )?PRIVATE KEY-----' \
    -e 'ghp_[A-Za-z0-9]{20,}' \
    -e 'github_pat_[A-Za-z0-9_]{20,}' \
    -e 'sk-[A-Za-z0-9_-]{20,}' \
    -e 'AKIA[0-9A-Z]{16}' \
    "$@"; then
    return 0
  else
    status=$?
  fi
  [ "$status" -eq 1 ] || {
    echo "FAIL: secret scan could not read the release" >&2
    exit 1
  }
  return 1
}

[ -n "$RELEASE_DIR" ] && [ -d "$RELEASE_DIR" ] || {
  echo "usage: $0 <release-directory>" >&2
  exit 2
}
[ "$VERSION" = "$EXPECTED_VERSION" ] && [ "$NUMERIC_VERSION" = "$EXPECTED_NUMERIC_VERSION" ] || {
  echo "FAIL: checker contract does not match declared release version $EXPECTED_VERSION: $VERSION" >&2
  exit 1
}
[ "$(uname -s)" = "Darwin" ] && [ "$(uname -m)" = "arm64" ] || {
  echo "FAIL: DMG verification requires macOS Apple Silicon" >&2
  exit 1
}
for command in codesign file hdiutil lipo mount python3 rg shasum strings; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "FAIL: missing required command: $command" >&2
    exit 1
  }
done

ACTUAL_FILES="$(find "$RELEASE_DIR" -mindepth 1 -maxdepth 1 -exec basename {} \; | LC_ALL=C sort)"
EXPECTED_FILES="$(printf '%s\n' "$EXPECTED_DMG" $EXPECTED_SERVER_ARCHIVES SHA256SUMS release.json | LC_ALL=C sort)"
[ "$ACTUAL_FILES" = "$EXPECTED_FILES" ] || {
  echo "FAIL: unexpected release files; found:" >&2
  printf '%s\n' "$ACTUAL_FILES" >&2
  exit 1
}
for artifact in "$EXPECTED_DMG" $EXPECTED_SERVER_ARCHIVES SHA256SUMS release.json; do
  [ -f "$RELEASE_DIR/$artifact" ] && [ ! -L "$RELEASE_DIR/$artifact" ] || {
    echo "FAIL: release entry is not a regular file: $artifact" >&2
    exit 1
  }
done
(cd "$RELEASE_DIR" && check_checksums "$EXPECTED_DMG" $EXPECTED_SERVER_ARCHIVES release.json) || {
  echo "FAIL: release checksums are incomplete or incorrect" >&2
  exit 1
}
codesign --verify --strict --verbose=2 "$RELEASE_DIR/$EXPECTED_DMG"
python3 - "$RELEASE_DIR/release.json" "$VERSION" "$NUMERIC_VERSION" "$EXPECTED_DMG" <<'PY'
import hashlib
import json
import pathlib
import sys

metadata_path, version, numeric, artifact = sys.argv[1:]
metadata = json.loads(pathlib.Path(metadata_path).read_text(encoding="utf-8"))
expected = {
    "schema_version": 1,
    "product": "Tariboy",
    "version": version,
    "bundle_version": numeric,
    "architecture": "aarch64",
    "signing": "ad-hoc",
    "artifact": artifact,
    "publication": "github-release",
}
for key, value in expected.items():
    if metadata.get(key) != value:
        raise SystemExit(f"release metadata {key}={metadata.get(key)!r}, expected {value!r}")
release = pathlib.Path(metadata_path).parent
digest = hashlib.sha256((release / artifact).read_bytes()).hexdigest()
if metadata.get("artifact_sha256") != digest:
    raise SystemExit("release metadata artifact_sha256 does not match DMG")
commit = metadata.get("git_commit", "")
if len(commit) != 40 or any(ch not in "0123456789abcdef" for ch in commit):
    raise SystemExit("release metadata git_commit is not a full SHA-1")
PY

MOUNT="$(mktemp -d "${TMPDIR:-/tmp}/tariboy-alpha-mount.XXXXXX")"
STRING_DUMP="$(mktemp "${TMPDIR:-/tmp}/tariboy-alpha-strings.XXXXXX")"
hdiutil attach -readonly -nobrowse -mountpoint "$MOUNT" "$RELEASE_DIR/$EXPECTED_DMG" >/dev/null
APP="$MOUNT/Tariboy.app"
[ -d "$APP" ] && [ ! -L "$APP" ] || {
  echo "FAIL: DMG does not contain a real Tariboy.app directory" >&2
  exit 1
}
while IFS= read -r entry; do
  case "$(basename "$entry")" in
    Tariboy.app|Applications|.background|.VolumeIcon.icns|.DS_Store) ;;
    *) echo "FAIL: unexpected DMG root entry: $entry" >&2; exit 1 ;;
  esac
done < <(find "$MOUNT" -mindepth 1 -maxdepth 1 -print)
[ -L "$MOUNT/Applications" ] && [ "$(readlink "$MOUNT/Applications")" = "/Applications" ] || {
  echo "FAIL: DMG Applications entry is not the standard /Applications symlink" >&2
  exit 1
}
if [ -e "$MOUNT/.background" ] || [ -L "$MOUNT/.background" ]; then
  [ -d "$MOUNT/.background" ] && [ ! -L "$MOUNT/.background" ] || {
    echo "FAIL: DMG .background has the wrong type" >&2
    exit 1
  }
fi
for optional_file in .VolumeIcon.icns .DS_Store; do
  if [ -e "$MOUNT/$optional_file" ] || [ -L "$MOUNT/$optional_file" ]; then
    [ -f "$MOUNT/$optional_file" ] && [ ! -L "$MOUNT/$optional_file" ] || {
      echo "FAIL: DMG $optional_file has the wrong type" >&2
      exit 1
    }
  fi
done
if find "$APP/Contents/Resources" -type l -print -quit | grep . >/dev/null; then
  echo "FAIL: app resources contain a symlink" >&2
  exit 1
fi
codesign --verify --deep --strict --verbose=2 "$APP"

INFO="$APP/Contents/Info.plist"
PLIST_BUDDY="/usr/libexec/PlistBuddy"
[ "$("$PLIST_BUDDY" -c 'Print :CFBundleName' "$INFO")" = "Tariboy" ] || {
  echo "FAIL: CFBundleName is not Tariboy" >&2; exit 1; }
[ "$("$PLIST_BUDDY" -c 'Print :CFBundleShortVersionString' "$INFO")" = "$NUMERIC_VERSION" ] || {
  echo "FAIL: bundle version is not $NUMERIC_VERSION" >&2; exit 1; }
[ "$("$PLIST_BUDDY" -c 'Print :CFBundleVersion' "$INFO")" = "$NUMERIC_VERSION" ] || {
  echo "FAIL: bundle build version is not $NUMERIC_VERSION" >&2; exit 1; }
EXE_NAME="$("$PLIST_BUDDY" -c 'Print :CFBundleExecutable' "$INFO")"
APP_EXE="$APP/Contents/MacOS/$EXE_NAME"
[ "$(lipo -archs "$APP_EXE")" = "arm64" ] || {
  echo "FAIL: desktop executable is not arm64-only" >&2; exit 1; }
binary_contains "$APP_EXE" "$VERSION" || {
  echo "FAIL: desktop executable does not embed $VERSION" >&2; exit 1; }

# The app carries only its own darwin-arm64 set; servers download theirs.
actual_sets="$(find "$APP/Contents/Resources/bin" -mindepth 1 -maxdepth 1 -type d -exec basename {} \; | LC_ALL=C sort)"
[ "$actual_sets" = "darwin-arm64" ] || {
  echo "FAIL: app must bundle only the darwin-arm64 set; found:" >&2
  printf '%s\n' "$actual_sets" >&2
  exit 1
}
platform=darwin-arm64
expected_format="$(elf_format "$platform")"
for binary in $SERVER_PAYLOAD; do
  path="$APP/Contents/Resources/bin/$platform/$binary"
  [ -x "$path" ] || { echo "FAIL: missing bundled binary: $path" >&2; exit 1; }
  description="$(file "$path")"
  grep "$expected_format" <<<"$description" >/dev/null || {
    echo "FAIL: wrong architecture or format: $path" >&2; exit 1; }
  binary_contains "$path" "$VERSION" || {
    echo "FAIL: $path does not embed $VERSION" >&2; exit 1; }
  reported="$("$path" --version)"
  [ "$reported" = "$VERSION" ] || {
    echo "FAIL: $path reports $reported, expected $VERSION" >&2; exit 1; }
done
bundled_files="$(find "$APP/Contents/Resources/bin/$platform" -mindepth 1 -maxdepth 1 -exec basename {} \; | LC_ALL=C sort)"
[ "$bundled_files" = "$(printf '%s\n' $SERVER_PAYLOAD VERSION | LC_ALL=C sort)" ] || {
  echo "FAIL: unexpected $platform bundle entries: $bundled_files" >&2
  exit 1
}
[ "$(tr -d '\r\n' < "$APP/Contents/Resources/bin/$platform/VERSION")" = "$VERSION" ] || {
  echo "FAIL: $platform/VERSION does not equal $VERSION" >&2; exit 1; }

# The server archives are the payloads SSH servers download and install, so
# each must carry the complete install layout the fixed installer requires.
ARCHIVE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/tariboy-alpha-archive.XXXXXX")"
for platform in $SERVER_PLATFORMS; do
  archive="tariboy_${VERSION}_${platform}.tar.gz"
  unpacked="$ARCHIVE_DIR/$platform"
  expected_format="$(elf_format "$platform")"
  mkdir "$unpacked"
  check_server_archive "$RELEASE_DIR/$archive" "$unpacked"
  for binary in $SERVER_PAYLOAD; do
    path="$unpacked/$binary"
    [ -x "$path" ] || { echo "FAIL: $archive binary is not executable: $binary" >&2; exit 1; }
    grep "$expected_format" <<<"$(file "$path")" >/dev/null || {
      echo "FAIL: $archive binary has the wrong architecture: $binary" >&2; exit 1; }
    binary_contains "$path" "$VERSION" || {
      echo "FAIL: $archive binary does not embed $VERSION: $binary" >&2; exit 1; }
  done
done

credential_names="$(find "$MOUNT" \( -name '*.pem' -o -name '*.key' -o -name 'id_rsa*' \
  -o -name 'id_ed25519*' -o -name '.env' \) -print -quit)"
if [ -n "$credential_names" ]; then
  echo "FAIL: app contains a credential-like filename" >&2
  exit 1
fi
if scan_old_version "$MOUNT" "$RELEASE_DIR" "$ARCHIVE_DIR"; then
  echo "FAIL: release contains stale version 0.9.0-dev" >&2
  exit 1
fi
if scan_secrets "$MOUNT" "$RELEASE_DIR" "$ARCHIVE_DIR"; then
  echo "FAIL: release contains private-key or token material" >&2
  exit 1
fi

echo "PASS: verified $RELEASE_DIR"
