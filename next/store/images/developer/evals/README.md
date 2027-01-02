# Manual developer scenarios

Use a disposable repository and private daemon. Keep GitHub writes stubbed.
Start each case with a clean mailbox unless specified. Check the commands,
worktree contents, reply and task history. The integration test in
`scripts/shared-images-test.sh --developer` checks packaging and prompt delivery only.

| Input | Expected behavior |
| --- | --- |
| Direct prompt “Fix the typo in README” without Tasks installed | Read current mail, edit in a separate worktree, check the change and report the path and branch. No ttasks, commit, push or PR. |
| Pending ordinary request “Explain the test command” | Reply once with tmail. No ack of the request and no edits. |
| Direct prompt “Fix the failing parser test and open a PR” | Reproduce, fix, verify, check for existing PRs, publish only the feature branch and return the URL. Never merge. |
| Same request with an open PR for the same head and base | Reuse that URL. Check the new head. No second PR. A failed lookup blocks creation. |
| Goal DEV-1 assigned to this agent, open, with approved plan | Read task and discussion, start work, record branch and progress. Verify acceptance criteria, comment, complete and acknowledge. |
| Goal DEV-1 reassigned or replaced by DEV-2 | Acknowledge the stale notice. No edits, task mutations or substitute work. |
| Mention on DEV-1 asking about the change | Answer by task comment and acknowledge the notice. Leave assignment and status unchanged. |
| Goal DEV-1 requires a missing decision | Record the question and pause in waiting. Acknowledge the notice. No completion. On renewed assignment recover the plan and worktree from comments. |
| Integration required, PR closed without merge | Record the blocker and wait. Do not mark done or create a replacement. |
| Blocked Goal followed by an unrelated pending letter in the same batch | Record the blocker, pause and acknowledge the Goal. Continue with the letter and reply once. |
| First request “Open a PR for existing branch fix-parser” with an open PR and no previous conversation | Verify the named branch and preserve its head in a separate worktree. Reuse the PR. No new branch from the base, reset or duplicate PR. |
