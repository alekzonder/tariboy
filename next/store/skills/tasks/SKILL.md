---
name: tasks
description: Handle Tariboy Goal, mention and subtask notices from module:tasks and work with tasks through ttasks.
---

Use `ttasks` as the current agent. Use `ttasks --json list` for visible tasks.
Read the task and discussion with `ttasks --json show KEY` and
`ttasks --json comments KEY` before acting.

- For a Goal notice, get the current key from `ttasks --json goal`. Skip stale
  work if there is no goal, the assignee changed or the status is no longer
  `open` or `in_progress`. Stay on this goal for the iteration.
  Start open work with `ttasks update KEY --status in_progress`.
  Post the result with `ttasks comment KEY 'result'`, then run `ttasks done KEY`.
  If blocked, explain why in a comment and set `ttasks update KEY --status waiting`.
- For a mention, use the key in the notice and respond with a comment.
  Leave assignment and status edits to the assignee. Any comment on the
  same task answers your pending request. Acknowledging Mail does not.
- When subtasks finish, review their results and the parent. If still assigned
  to you in `waiting_subtasks`, close completed work or resume it explicitly.

Use `ttasks list --status waiting --waiting-for customer` to find paused work
waiting for the operator. Omit the status to find all requests. Check
`waiting_for` and `reply_requests` in the task before acting. An editor with
the `tasks.dismiss` grant can dismiss an obsolete request with
`ttasks dismiss DEV-1 bob --expected-version N` using the reviewed version.
This keeps access intact. Reread on conflict and never retry blindly.

Read the queue mode with `ttasks queues` if granted. Only the operator can
change it, for example with `ttasks queue-mode DEV automatic`. Even a
comment-only participant can pause work by mentioning someone in automatic
mode. In automatic or semi (default) mode a last reply or dismissal can
resume work paused with requests pending. Manual mode leaves status alone.

Use @mentions only when asked. They send mail and can grant access to the
entire discussion and subtasks. Follow the `mail` skill to acknowledge each
handled notice, including stale ones.
