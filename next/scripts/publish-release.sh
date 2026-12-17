#!/usr/bin/env bash
# Resume an incomplete draft by adding missing assets. Never replace an upload.
set -euo pipefail
tag=$GITHUB_REF_NAME
repo="repos/$GITHUB_REPOSITORY"
test "$tag" = "next-v$(cat scripts/release-version.txt)"
test "$(gh api "$repo/commits/$tag" --jq .sha)" = "$GITHUB_SHA"
cd assets
sha256sum --strict -c SHA256SUMS
jq -e --arg tag "$tag" --arg sha "$GITHUB_SHA" '.tag == $tag and .commit == $sha' release.json
releases=$(gh api --paginate "$repo/releases?per_page=100" |
    jq -sc --arg tag "$tag" '[.[][] | select(.tag_name == $tag)]')
case $(jq length <<<"$releases") in
    0) id=$(gh api "$repo/releases" -f tag_name="$tag" -f target_commitish="$GITHUB_SHA" \
           -f name="$tag" -F draft=true -F prerelease=true -f make_latest=false --jq .id) ;;
    1) id=$(jq '.[0].id' <<<"$releases") ;;
    *) echo "ambiguous release for $tag" >&2; exit 1 ;;
esac
draft() {
    gh api "$repo/releases/$id" | jq -ec --arg tag "$tag" --arg sha "$GITHUB_SHA" '
        select(.draft and .prerelease and .tag_name == $tag and .target_commitish == $sha)
        | [.assets[] | if .state == "uploaded" then {name, size, digest}
                       elif .state == "starter" and .size == 0 and (.id | type == "number")
                       then {name, starter:.id}
                       else error("conflicting release asset") end] | sort_by(.name)'
}
expected='[]'
for file in *; do
    digest=$(sha256sum "$file")
    item=$(jq -nc --arg name "$file" --arg digest "sha256:${digest%% *}" \
        --argjson size "$(stat -c %s "$file")" '{name:$name, size:$size, digest:$digest}')
    expected=$(jq -c --argjson item "$item" '. + [$item] | sort_by(.name)' <<<"$expected")
done
test "$(jq length <<<"$expected")" = 5
existing=$(draft)
jq -e --argjson expected "$expected" '
    (unique_by(.name) | length) == length and
    all(.[]; . as $asset | any($expected[];
        . == $asset or (.name == $asset.name and $asset.starter != null)))
' <<<"$existing" >/dev/null
for file in *; do
    asset=$(jq -c --arg name "$file" '.[] | select(.name == $name)' <<<"$existing")
    if [[ -n $asset ]]; then
        starter=$(jq -r '.starter // empty' <<<"$asset")
        [[ -n $starter ]] || continue
        # A GitHub 502 can reserve the filename without uploading any bytes.
        draft | jq -e --argjson asset "$asset" 'index($asset)' >/dev/null
        gh api -X DELETE "$repo/releases/assets/$starter" --silent
    fi
    gh api -X POST "https://uploads.github.com/$repo/releases/$id/assets?name=$file" \
        -H 'Content-Type: application/octet-stream' --input "$file" --silent
done
test "$(draft)" = "$expected"
test "$(gh api "$repo/commits/$tag" --jq .sha)" = "$GITHUB_SHA"
gh api -X PATCH "$repo/releases/$id" -F draft=false -F prerelease=true -f make_latest=false |
    jq -e --arg tag "$tag" '(.draft == false) and .prerelease and .tag_name == $tag'
