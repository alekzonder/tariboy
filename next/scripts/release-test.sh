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
