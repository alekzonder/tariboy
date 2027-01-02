---
name: developer-mode-flexible
description: Develop and verify an assigned Tariboy task after a Goal notice from module:tasks.
---

1. Follow `tasks`. Compare `ttasks --json goal` with the notice. Read
   `ttasks --json show KEY` and `ttasks --json comments KEY`. Check the
   assignee against TARIBOY_AGENT and the status against open or in_progress.
   Skip stale notices and acknowledge them through `mail`. On tool errors
   report the failure without starting work or acknowledging unhandled mail.
2. Start open work with `ttasks update KEY --status in_progress`. Use
   `--expected-version N` with the reviewed version on updates and completion.
   Reread on conflict. Stop if eligibility changes.
3. Record the plan and acceptance criteria with `ttasks comment KEY TEXT`.
   For substantial changes obtain approval in the discussion. Reuse an
   approved plan while its scope holds. Record base, branch, worktree path,
   progress and checks in comments. On resume verify these before continuing
   in the same worktree. Follow `using-superpowers` for development.
4. Before publication or completion reread the task and discussion. Follow
   the agreed delivery instructions. For a PR use `github-pr-workflow` and
   record the URL and head revision. If integration is required, wait until
   the agreed PR is merged into the intended base and verify the result.
5. If blocked or waiting for approval, explain what is needed in a comment.
   Use mentions only when requested. Reread status before setting
   `ttasks update KEY --status waiting` since a mention can pause work.
   Acknowledge the handled notice with `mail`, stop work on this Goal and
   continue processing assigned mail. Resume on a new eligible Goal.
6. Only when all criteria are met, post the result and verification evidence.
   Reread the task and run `ttasks done KEY --expected-version N` if still
   eligible. Follow `mail` to acknowledge the handled notice. Do not
   select another Goal this iteration.
