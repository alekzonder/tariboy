#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d /tmp/tb-lib.XXXXXXXX)
export GOWORK=off
make build-core BINDIR="$tmp/bin"
make build-module library BINDIR="$tmp/bin"
export HOME="$tmp/home" TARIBOY_BASE_DIR="$tmp/data" TARIBOY_RUNTIME_DIR="$tmp/run" TARIBOY_SHELL_ENV=1
mkdir "$HOME"
export PATH="$tmp/bin:$PATH"
cleanup() {
    tariboy daemon stop
    rm -rf "$tmp"
}
missing() {
    if tariboy --json library list 2>"$tmp/error"; then exit 1; fi
    grep -q usage_error "$tmp/error" || { cat "$tmp/error"; exit 1; }
}
TARIBOY_SETTINGS_OPERATORS=local tariboy daemon start
trap cleanup EXIT
missing
dir="$tmp/bin/modules/library"
approved=$(python3 -c 'import json,sys; print(json.dumps(json.load(open(sys.argv[1]))["permissions"]))' "$dir/module.json")
tariboy --json module install "$dir" --approved "$approved"
tariboy --json module enable library
tariboy --json library list
tariboy library source add --help
tariboy --json library save --source-id my --kind skill --name review --files '[{"path":"SKILL.md","content":"---\nname: review\ndescription: Check changes\n---\nReview."}]' > "$tmp/skill"
skill=$(python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["ref"]))' < "$tmp/skill")
tariboy --json library prepare --ref "$skill" | python3 -c 'import json,sys; assert json.load(sys.stdin)["source_id"] == "module:library:my"'
mkdir -p "$TARIBOY_BASE_DIR/modules/library/data/sources/demo"
tariboy --json library source add --name demo --kind dir --address "$TARIBOY_BASE_DIR/modules/library/data/sources/demo"
tariboy --json library list --kind skill
prompt_ref() {
    python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["ref"]))'
}
original="$TARIBOY_BASE_DIR/modules/library/data/sources/demo/prompts"
mkdir "$original"
printf '%s\n' --- 'name: review' --- 'Review $skill' > "$original/review.md"
remote=$(tariboy --json library list --kind prompt | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["entries"][0]["ref"]))')
local_ref=$(tariboy --json library prompt copy --ref "$remote" | prompt_ref)
edited=$(printf 'Local edit\n' | tariboy --json library prompt edit --ref "$local_ref" --body - | prompt_ref)
tariboy --json library prompt show --ref "$edited" | python3 -c 'import json,sys; assert json.load(sys.stdin)["body"] == "Local edit\n"'
if tariboy --json library prompt delete --ref "$local_ref" 2>"$tmp/conflict"; then exit 1; fi
grep -q "revision changed" "$tmp/conflict" || { cat "$tmp/conflict"; exit 1; }
tariboy --json library prompt delete --ref "$edited"
tariboy --json library prompt show --ref "$remote" | python3 -c 'import json,sys; assert json.load(sys.stdin)["body"] == "Review $skill\n"'
tariboy --json library prompt create --name example --description Example --body 'Test this.'
ref=$(tariboy --json library save --source-id my --kind image-source --name demo --files '[{"path":"Tariboyfile.yaml","content":"schema_version: 4\nskills:\n  - dir: ./skills/review\n"},{"path":"skills/review/SKILL.md","content":"---\nname: review\ndescription: Check changes\n---\nReview."}]' | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["ref"]))')
tariboy --json library image build --ref "$ref" --name demo --tag trial
tariboy --json image inspect demo:trial
tariboy --json library list --kind image --query trial | python3 -c 'import json,sys; assert [e["name"] for e in json.load(sys.stdin)["entries"]] == ["demo:trial"]'
mkdir "$tmp/external"
external() {
    tariboy --json library source add --name external --kind dir --address "$tmp/external"
}
if external 2>"$tmp/error"; then exit 1; fi
grep -q "choose an existing directory" "$tmp/error"
python3 - "$TARIBOY_RUNTIME_DIR"/*/rpc.sock <<'PYTHON'
import http.client, json, socket, sys

def rpc(method, **params):
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(10)
        sock.connect(sys.argv[1])
        client = http.client.HTTPConnection("local")
        client.sock = sock
        request = dict(jsonrpc="2.0", method=method, id=1, params=params)
        client.request("POST", "/rpc", json.dumps(request), {"Content-Type": "application/json"})
        return json.load(client.getresponse())["result"]

snapshot = rpc("daemon.module-settings")
module, = snapshot["modules"]
assert module["name"] == "library"
field, = module["fields"]
assert field["key"] == "sources.restrict_directory" and field["value"] == "true"
updated = rpc("daemon.configure-module", instance=snapshot["instance"], name="library",
              revision=module["revision"], changes={field["key"]: "false"})
assert updated["modules"][0]["fields"][0]["value"] == "false"
PYTHON
if external 2>"$tmp/error"; then exit 1; fi
tariboy module restart library
external
tariboy --json module disable library
tariboy --json image inspect demo:trial
missing
