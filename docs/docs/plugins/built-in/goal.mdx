---
title: goal
description: Receive or set the selected Native Task and AI usage attribution.
sidebar:
  label: goal
  icon: target
---

`goal` is included in the official Store's `basic` source. It provides one command:
`scripts/goal.sh set <TASK-KEY>`.

Before the harness starts, the supervised Tasks module selects the
[iteration task](/docs/architecture/iteration-loop#the-iteration-task)
from the Goal and open letters. The core labels the AI-proxy lease with
`task_id` and `epic_id` when present. Without a Tasks provider the loop
runs in request mode without these labels. An enabled provider that cannot
prepare the iteration causes preparation to fail.

When an iteration begins without a Goal, the agent can create or claim a task
with the separate `tasks` capability, then set it as the current Goal. The
command calls `POST /tools/goal/set`, which the `tasks` module serves
for the capability `goal`. The module accepts only an active task assigned to
that agent and resolves its top-level root. It then has the core set the live
proxy lease's labels and the iteration's focus key, each only when empty, and
then persists the selection. The focus key is recorded only when the call
labelled or matched exactly one live lease and the core holds a focus entry for
that iteration with an empty key: an iteration prepared without the
`iteration.prepare` provider, or one of a `bare` image, gets the labels and no
key. When the selection is refused after the lease was
set, the module takes the labels and the key back. Usage already recorded
before `set` remains unattributed; only later requests receive the task and
root keys. The command is idempotent for the same key and rejects replacement
with a different Goal. While the `tasks` module is not running, the command
fails with `503 module_unavailable`. See
[Selecting a Goal during an iteration](/docs/architecture/iteration-loop#selecting-a-goal-during-an-iteration).

Package the Goal skill and render the runtime value explicitly:

```yaml Tariboyfile.yaml
plugins:
  - name: goal
skills:
  - dir: ../../skills/goal
prompts:
  - runtime: goal
```

The Goal skill explains selection and attribution. Use the separate
[`tasks`](/docs/plugins/built-in/tasks) capability and skill to read or mutate
the authoritative Native Task.
