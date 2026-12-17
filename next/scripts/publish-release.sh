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
        | [.assets[] | {name, size, digest}] | sort_by(.name)'
}
existing=$(draft)
expected='[]'
for file in *; do
    digest=$(sha256sum "$file")
    item=$(jq -nc --arg name "$file" --arg digest "sha256:${digest%% *}" \
        --argjson size "$(stat -c %s "$file")" '{name:$name, size:$size, digest:$digest}')
    expected=$(jq -c --argjson item "$item" '. + [$item] | sort_by(.name)' <<<"$expected")
    if ! jq -e --argjson item "$item" 'index($item)' <<<"$existing" >/dev/null; then
        gh api -X POST "https://uploads.github.com/$repo/releases/$id/assets?name=$file" \
            -H 'Content-Type: application/octet-stream' --input "$file" --silent
    fi
done
test "$(jq length <<<"$expected")" = 5
test "$(draft)" = "$expected"
test "$(gh api "$repo/commits/$tag" --jq .sha)" = "$GITHUB_SHA"
gh api -X PATCH "$repo/releases/$id" -F draft=false -F prerelease=true -f make_latest=false |
    jq -e --arg tag "$tag" '(.draft == false) and .prerelease and .tag_name == $tag'
