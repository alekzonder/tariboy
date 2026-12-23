#!/usr/bin/env bash
# Package the native build and exercise the published bootstrap without network access.
set -euo pipefail
[[ $(uname -s) == Linux ]] || exit 0
tmp=$(mktemp -d /tmp/tb-release.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
export HOME="$tmp/home" TARIBOY_BASE_DIR="$tmp/base" TARIBOY_RUNTIME_DIR="$tmp/run"
export assets="$tmp/assets"
mkdir "$HOME" "$assets"
version=$(cat scripts/release-version.txt)
# Exercise version changes in a disposable copy of the pinned files.
mkdir "$tmp/pins"
cp --parents README.md docs/docs/{quickstart,security-controls,support}.mdx \
    {internal,tbox/internal}/version/version.go scripts/{set-version.sh,release-version.txt} "$tmp/pins"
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
tar --format=ustar --mtime=@0 --owner=0 --group=0 -czf "$assets/$archive" -C "${1:-bin}" tariboy tariboyd tariboy-mail tariboy-shim
# The other architecture is exercised by its own native job.
case $arch in
    x86_64) other=aarch64 ;;
    aarch64) other=x86_64 ;;
    *) exit 1 ;;
esac
ln "$assets/$archive" "$assets/tariboy_${version}_linux-$other.tar.gz"
commit=0000000000000000000000000000000000000000
if python3 scripts/release.py next-v0.1.0 "$commit" "$assets"; then exit 1; fi
python3 scripts/release.py "next-v$version" "$commit" "$assets"
# A failed upload can leave an empty starter that blocks the next POST.
cat >"$tmp/gh" <<'GH'
#!/usr/bin/env bash
set -euo pipefail
state="$HOME/draft"
case "$2 ${3:-}" in
    */commits/*) echo "$GITHUB_SHA" ;;
    --paginate*) jq -s . "$state" ;;
    */releases/1*) cat "$state" ;;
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
    if bash scripts/publish-release.sh; then exit 1; fi
    jq -e '.draft and (.assets | length == 2)' "$HOME/draft"
    cp "$HOME/draft" "$HOME/original"
    jq '.assets[1].size = 1' "$HOME/original" >"$HOME/draft"
    if bash scripts/publish-release.sh; then exit 1; fi
    jq -e '.assets[1].size == 1' "$HOME/draft"
    mv "$HOME/original" "$HOME/draft"
    bash scripts/publish-release.sh
    jq -e '(.draft == false) and (.assets | length == 5)' "$HOME/draft"
)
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
if [[ $# == 2 ]]; then
    mkdir -p "$2"
    cp "$assets/$archive" "$2/"
fi
