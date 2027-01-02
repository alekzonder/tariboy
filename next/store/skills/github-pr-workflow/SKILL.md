---
name: github-pr-workflow
description: Open or check a GitHub pull request for a direct request or assigned task using Git and gh.
---

Work in the verified feature worktree. Confirm the GitHub repository,
remote, head owner, branch and base. Use `gh auth status` without displaying
tokens. A missing tool, ambiguous target or failed lookup blocks publication.
Never treat a failed query as an empty result.

1. Look up a recorded PR first. Otherwise run
   `gh pr list --state all --head "$branch" --json number,url,state,baseRefName,headRepositoryOwner,headRepository`.
   Match the head repository and branch and verify the base. Reuse the
   matching open PR. For conflicting targets, multiple candidates or a
   closed PR, report the state and ask before creating a replacement.
2. For a read-only check skip all writes. For requested publication verify
   the changes, review the staged diff, commit only intended paths and push
   the feature branch to the confirmed remote without force. Recheck for
   an existing PR after pushing and after any ambiguous write result.
3. Only when requested and no matching PR exists, prepare a Markdown body
   with summary, tests and risks using `cli-text`. For a same-repository PR run
   `gh pr create --base "$base" --head "$branch" --title "$title" --body-file "$body"`.
   For a fork use the verified owner-qualified head. Record the returned URL.
4. Run `gh pr view "$url" --json state,baseRefName,headRefOid,reviewDecision,reviews,comments,mergedAt,mergeCommit`
   and `gh pr checks "$url"`. Compare the head with the reviewed commit.
   Distinguish pending, failing, absent and successful checks. A new head
   invalidates earlier evidence. Report the URL, revision and any blockers.
   Recheck on the next authorized request or task wake. There is no background
   monitor. Never merge, approve, or close the PR yourself.
