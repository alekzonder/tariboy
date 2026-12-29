#!/usr/bin/env bash
# Package the native build and exercise the published bootstrap without network access.
set -euo pipefail
[[ $(uname -s) == Linux ]] || exit 0
# Backend tests core alone. Tag runners export one native pair each.
if [[ $# -gt 3 || ( $# == 2 && $2 != --core-only ) ]]; then
    echo "usage: release-test.sh [BIN [--core-only | CORE_DIR UI_DIR]]" >&2
    exit 2
fi
tmp=$(mktemp -d /tmp/tb-release.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
if [[ $# -lt 2 ]]; then
    # Keep Go's build caches when switching to an isolated home.
    GOCACHE=$(go env GOCACHE)
    GOMODCACHE=$(go env GOMODCACHE)
    export GOCACHE GOMODCACHE
fi
export HOME="$tmp/home" TARIBOY_BASE_DIR="$tmp/base" TARIBOY_RUNTIME_DIR="$tmp/run"
export assets="$tmp/core"
mkdir "$HOME" "$assets"
version=$(cat scripts/release-version.txt)
# Exercise version changes in a disposable copy of the pinned files.
mkdir "$tmp/pins"
cp --parents README.md docs/docs/{quickstart,security-controls,support}.mdx \
    internal/version/version.go scripts/{set-version.sh,release-version.txt} "$tmp/pins"
(
    cd "$tmp/pins"
    bash scripts/set-version.sh 1.2.3
    bash scripts/set-version.sh --check
    test "$(cat scripts/release-version.txt)" = 1.2.3
    if bash scripts/set-version.sh 1.02.4; then exit 1; fi
    echo '1.2.3' >>README.md
    if bash scripts/set-version.sh 1.2.4; then exit 1; fi
    test "$(cat scripts/release-version.txt)" = 1.2.3
)
arch=$(uname -m)
archive="tariboy_${version}_linux-$arch.tar.gz"
package_core() {
    tar --format=ustar --mtime=@0 --owner=0 --group=0 --mode=0755 -czf "$assets/tariboy_${version}_linux-$1.tar.gz" \
        -C "$2" tariboy tariboyd tariboy-mail tariboy-shim
}
bin=${1:-bin}
if [[ ${GITHUB_ACTIONS:-} == true && ${GITHUB_REF:-} == "refs/tags/next-v$version" ]]; then
    test "$("$bin/tariboy" version)" = "$version"
    test "$("$bin/tariboyd" --version)" = "$version"
    "$bin/tariboy" --json version | python3 -c '
import json, os, sys
info = json.load(sys.stdin)
assert info["channel"] == "release" and info["revision"] == os.environ["GITHUB_SHA"] and not info["dirty"]
'
fi
package_core "$arch" "$bin"
case $arch in
    x86_64) other=aarch64 goarch=arm64 ;;
    aarch64) other=x86_64 goarch=amd64 ;;
    *) exit 1 ;;
esac
commit=${GITHUB_SHA:-0000000000000000000000000000000000000000}
if [[ ${2:-} != --core-only ]]; then
    mkdir "$tmp/ui"
    python3 scripts/ui-release.py pack "$version" "$commit" "$tmp/ui" "$arch" "$bin/modules/ui" "$tmp/native"
    bash scripts/ui-host-test.sh "$bin" "$tmp/native/ui"
fi
if [[ $# -lt 2 ]]; then
    # Only the offline publication test needs both platforms on one machine.
    CGO_ENABLED=0 GOARCH="$goarch" make build-core BINDIR="$tmp/cross"
    package_core "$other" "$tmp/cross"
    cp -R "$bin/modules/ui" "$tmp/other"
    CGO_ENABLED=0 GOARCH="$goarch" GOWORK=off go build -C modules/ui -trimpath -o "$tmp/other/tariboy-module-ui" .
    python3 scripts/ui-release.py pack "$version" "$commit" "$tmp/ui" "$other" "$tmp/other" "$tmp/cross-ui"
else
    # Bootstrap only downloads the native archive. The other runner tests its own.
    ln "$assets/$archive" "$assets/tariboy_${version}_linux-$other.tar.gz"
fi
if python3 scripts/release.py next-v0.1.0 "$commit" "$assets"; then exit 1; fi
python3 scripts/release.py "next-v$version" "$commit" "$assets"
if [[ $# -lt 2 ]]; then
    python3 scripts/ui-release-test.py
    cp -R "$assets" "$tmp/assets"
    python3 scripts/ui-release.py assemble "$version" "$commit" "$tmp/assets" "$tmp/ui"
    # A failed upload can leave an empty starter that blocks the next POST.
    cat >"$tmp/gh" <<'GH'
#!/usr/bin/env bash
set -euo pipefail
state="$HOME/draft"
case "$2 ${3:-}" in
    */commits/*) echo "$GITHUB_SHA" ;;
    --paginate*) jq -s . "$state" ;;
    */releases/1*)
        if [[ -e $HOME/conflict ]] && jq -e '.assets | length == 8' "$state" >/dev/null; then
            jq '(.assets[] | select(.name == "UI-SHA256SUMS")).digest = "changed"' "$state"
        else
            cat "$state"
        fi ;;
    '-X POST')
        name=${4##*=}
        if jq -e --arg name "$name" '.assets[] | select(.name == $name)' "$state"; then
            echo '422 duplicate asset' >&2
            exit 1
        fi
        if [[ $name == install.sh && ! -e $HOME/failed ]]; then
            touch "$HOME/failed"
            jq '.assets += [{id:9,name:"install.sh",size:0,state:"starter"}]' "$state" >"$state.new"
            mv "$state.new" "$state"
            echo '502 bad gateway' >&2
            exit 1
        fi
        digest=$(sha256sum "$name")
        jq --arg name "$name" --arg digest "sha256:${digest%% *}" --argjson size "$(stat -c %s "$name")" \
            '.assets += [{name:$name,digest:$digest,size:$size,state:"uploaded"}]' "$state" >"$state.new" ;;
    '-X DELETE')
        test "$4" = repos/test/repo/releases/assets/9
        jq 'del(.assets[] | select(.id == 9))' "$state" >"$state.new" ;;
    '-X PATCH') jq '.draft = false' "$state" | tee "$state.new" ;;
    *) exit 1 ;;
esac
if [[ -f $state.new ]]; then mv "$state.new" "$state"; fi
GH
    chmod +x "$tmp/gh"
    jq '{tag_name:.tag,target_commitish:.commit,id:1,draft:true,prerelease:true,assets:[]}' "$assets/release.json" >"$HOME/draft"
    ln -s "$PWD/scripts" "$tmp/scripts"
    (
        cd "$tmp"
        export LC_ALL=C PATH="$tmp:/usr/bin:/bin" GITHUB_REPOSITORY=test/repo GITHUB_REF_NAME="next-v$version" GITHUB_SHA="$commit"
        touch assets/.unexpected
        if bash scripts/publish-release.sh; then exit 1; fi
        jq -e '.draft and (.assets | length == 0)' "$HOME/draft"
        rm assets/.unexpected
        if bash scripts/publish-release.sh; then exit 1; fi
        jq -e '.draft and any(.assets[]; .name == "install.sh" and .state == "starter")' "$HOME/draft"
        cp "$HOME/draft" "$HOME/original"
        jq '(.assets[] | select(.name == "install.sh")).size = 1' "$HOME/original" >"$HOME/draft"
        if bash scripts/publish-release.sh; then exit 1; fi
        jq -e '.draft and any(.assets[]; .name == "install.sh" and .size == 1)' "$HOME/draft"
        mv "$HOME/original" "$HOME/draft"
        touch "$HOME/conflict"
        if bash scripts/publish-release.sh; then exit 1; fi
        jq -e '.draft and (.assets | length == 8)' "$HOME/draft"
        rm "$HOME/conflict"
        bash scripts/publish-release.sh
        names=$(cd assets && printf '%s\n' * | jq -R . | jq -s 'sort')
        jq -e --argjson names "$names" '(.draft == false) and (.assets | length == 8)
            and ([.assets[].name] | sort == $names)' "$HOME/draft"
    )
fi
cat >"$tmp/curl" <<'CURL'
#!/usr/bin/env bash
set -eu
url=${!#}
[[ $url == https://github.com/alekzonder/tariboy/releases/download/next-v*/* ]]
cat "$assets/${url##*/}"
CURL
chmod +x "$tmp/curl"
install_release() {
    env -i HOME="$HOME" TARIBOY_BASE_DIR="$TARIBOY_BASE_DIR" TARIBOY_RUNTIME_DIR="$TARIBOY_RUNTIME_DIR" \
        assets="$assets" PATH="$tmp:/usr/bin:/bin" bash "$assets/install.sh" "$version"
}
sed -i "s/next-v/next-x/g" "$assets/release.json"
if install_release; then exit 1; fi
test ! -e "$HOME/.local"
python3 scripts/release.py "next-v$version" "$commit" "$assets"
mkdir -p "$HOME/.local/lib/tariboy/0.500.0" "$HOME/.local/bin"
if install_release; then exit 1; fi
rmdir "$HOME/.local/lib/tariboy/0.500.0" "$HOME/.local/lib/tariboy"
ln -s /foreign "$HOME/.local/bin/tariboy"
if install_release; then exit 1; fi
test "$(readlink "$HOME/.local/bin/tariboy")" = /foreign
unlink "$HOME/.local/bin/tariboy"
install_release
test ! -e "$TARIBOY_BASE_DIR"
if install_release; then exit 1; fi
bash scripts/tariboy-smoke.sh "$HOME/.local/bin"
if [[ $# == 3 ]]; then
    mkdir -p "$2" "$3"
    cp "$assets/$archive" "$2/"
    cp "$tmp/ui/tariboy-ui_${version}_linux-$arch.tar.gz" "$3/"
fi
