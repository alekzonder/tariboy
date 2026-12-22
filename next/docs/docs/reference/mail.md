---
title: Mail reference
description: Exchange requests, replies and notices.
sidebar:
  label: Mail
  icon: mail
---

The operator sends mail from the local operator identity. For example,
after creating alice in the [quickstart](../quickstart.mdx), run

```sh
tariboy mail send '["agent:alice"]' 'Ready?' --key readiness-1
tariboy mail list --sent
tariboy mail list
```

## Inside an iteration

Declare `mail` in the image and include a static instruction to run
`tmail current` at the start of every iteration. See `store/images/basic/mail.md`.
Creation and assignment grant image capabilities by default. Each call checks
the live grant. Revocation stops mail wakes and blocks further calls.

```sh
tmail current
tmail --json current
tmail read 7
tmail reply 7 'Ready'
tmail ack 8
tmail thread 7
tmail sent --after 7
```

Replace the example IDs with the IDs shown by the command. The private
iteration socket identifies the mailbox and iteration. Repeating `current`
shows the same assigned IDs with updated statuses. Later arrivals wait
for another iteration. The prompt contains no mail.

Viewing letters leaves them unread. Reply once to each pending request
before its deadline. A successful reply marks it read and answered.
Acknowledge each notice, incoming reply or deadline notification with
`tmail ack ID`. Acknowledgment marks the notice read without sending a
new letter. A request requires a reply and cannot be acknowledged.

An enabled agent wakes again for unhandled letters. Up to ten letters
are assigned per launch. Each assignment counts toward five attempts per
letter, even if the agent skips the command or the launch fails. After a
completed iteration the delay is one second. After consecutive failures it
starts at 30 seconds and doubles. Restarting preserves the count and delay.
Expired or closed requests stop waking the agent. After five attempts
unhandled letters remain visible in `tmail inbox` and pending requests
can still be answered manually during another run.

History includes closed and read mail. Continue with `--after` and the
last letter ID until a page is empty. See [delivery semantics](../architecture/messaging.mdx).
