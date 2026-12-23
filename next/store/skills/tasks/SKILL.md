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
  Leave the assignee and status unchanged.
- When subtasks finish, review their results and the parent. If still assigned
  to you in `waiting_subtasks`, close completed work or resume it explicitly.

Use @mentions only when asked. They send mail and can grant access to the
entire discussion and subtasks. Follow the `mail` skill to acknowledge each
handled notice, including stale ones.
