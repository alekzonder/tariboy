#!/usr/bin/env bash
# Exercise real clients and listeners without inheriting operator credentials.
set -euo pipefail
if [[ ${1:-} != --isolated ]]; then
    exec env -i PATH="$PATH" bash "$0" --isolated "${1:-$PWD/bin}"
fi
tmp=$(mktemp -d /tmp/tba.XXXXXXXX)
export HOME="$tmp" TARIBOY_BASE_DIR="$tmp/data" TARIBOY_RUNTIME_DIR="$tmp/run" TARIBOY_CONFIG="$tmp/server.yaml" TARIBOY_SHELL_ENV=1
bin="$2/tariboy"
cli() { "$bin" "$@"; }
root() { cli --context root "$@"; }
deny() {
    if "$@" >"$tmp/unexpected" 2>&1; then
        echo "unexpected success for $1" >&2
        exit 1
    fi
}
trap 'rm -rf "$tmp"' EXIT
read -r public admin < <(python3 - <<'PY'
import socket
sockets = [socket.socket() for _ in range(2)]
for sock in sockets:
    sock.bind(("127.0.0.1", 0))
print(*(sock.getsockname()[1] for sock in sockets))
PY
)
url=https://127.0.0.1:$public
cat > "$TARIBOY_CONFIG" <<YAML
mode: secure
listen: 127.0.0.1:$public
admin_listen: 127.0.0.1:$admin
auth:
  server_names: 127.0.0.1
YAML
# Separate base so the legacy/local checks cannot downgrade the secure one.
local_cli() {
    TARIBOY_CONFIG="" TARIBOY_BASE_DIR="$tmp/local" TARIBOY_ACCESS_MODE=local TARIBOY_LISTEN="127.0.0.1:$public" "$bin" "$@"
}
trap 'local_cli daemon stop >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
local_cli daemon start
TARIBOY_RPC_URL="http://127.0.0.1:$public/rpc" local_cli agent list
local_cli daemon stop
trap 'cli daemon stop >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
cli auth init --save-root-token
deny cli auth init
cli daemon start
deny cli auth root-token reset
test "$(root --json agent list)" = '[]'
test "$(curl -sS --noproxy '*' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$admin/rpc" -d '{}')" = 401
for user in alice bob; do
    root user create "$user" <<<"test-password-$user"
    root cert issue "$user" --name laptop --out "$tmp/$user"
    cli context add "$user" --url "$url" --ca-cert "$tmp/$user/ca.pem" \
        --client-cert "$tmp/$user/client.pem" --client-key "$tmp/$user/client.key"
done
deny curl -fsS --noproxy '*' --cacert "$tmp/alice/ca.pem" "$url/login" -d '{}'
cli context use alice
deny cli login bob <<<test-password-bob
cli login alice <<<test-password-alice
deny cli user list
test "$(cli --json agent list)" = '[]'
token=$(cli --json token create --name ci --ttl never | jq -er .token)
TARIBOY_TOKEN="$token" TARIBOY_CONTEXT=bob deny cli agent list
cli cert csr --out "$tmp/request"
root cert sign alice --name desktop --csr "$tmp/request/client.csr" --out "$tmp/signed"
cli context add other --url "$url" --ca-cert "$tmp/alice/ca.pem" \
    --client-cert "$tmp/signed/client.pem" --client-key "$tmp/request/client.key"
cli logout
deny cli agent list
TARIBOY_TOKEN="$token" cli agent list
id=$(root --json cert list --user alice | jq -er '.[]|select(.name=="laptop")|.id')
TARIBOY_URL="$url" TARIBOY_TOKEN="$token" TARIBOY_CA_CERT="$tmp/alice/ca.pem" \
    TARIBOY_CLIENT_CERT="$tmp/alice/client.pem" TARIBOY_CLIENT_KEY="$tmp/alice/client.key" cli agent list
TARIBOY_TOKEN="$token" python3 - "$bin" "$id" <<'PYTHON'
import os
import select
import subprocess
import sys
cli, cert_id = sys.argv[1:]
watch = subprocess.Popen([cli, "--json", "--watch", "agent", "list"], stdout=subprocess.PIPE)
try:
    if not select.select([watch.stdout], [], [], 10)[0] or watch.stdout.readline().strip() != b"[]":
        raise RuntimeError("no watch snapshot")
    env = os.environ.copy()
    del env["TARIBOY_TOKEN"]
    subprocess.run([cli, "--context", "root", "cert", "revoke", cert_id], check=True, env=env)
    watch.wait(timeout=10)
finally:
    if watch.poll() is None:
        watch.terminate()
        watch.wait(timeout=5)
PYTHON
TARIBOY_TOKEN="$token" deny cli agent list
TARIBOY_TOKEN="$token" cli --context other agent list
cli daemon restart
TARIBOY_TOKEN="$token" cli --context other agent list
root user delete alice
TARIBOY_TOKEN="$token" deny cli --context other agent list
cli daemon stop
cli --json auth root-token reset | jq -er .token >"$tmp/reset"
test ! -e "$TARIBOY_BASE_DIR/auth/root.token"
cli auth root-token reset --save-root-token
chmod 600 "$tmp/reset"
TARIBOY_ROOT_TOKEN_FILE="$tmp/reset" deny cli daemon start
cli daemon start --auth-recovery
deny cli daemon start
deny root agent list
root server renew >/dev/null
cli daemon stop
cli daemon start
test "$(root --json agent list)" = '[]'
cli daemon stop
if grep -RFq -- "$token" "$TARIBOY_BASE_DIR/logs"; then
    echo "token in log" >&2
    exit 1
fi
echo "Secure operator checks passed"
