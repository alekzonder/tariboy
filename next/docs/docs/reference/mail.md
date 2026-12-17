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

Declare `mail` in the image and grant it in the agent settings. Each
`tmail` call checks the current grant, including after daemon recovery.
Revoking it blocks the next call even though the command remains on PATH.
The runtime still delivers queued letters in the iteration prompt.
Watching sent mail reflects read receipts when an iteration claims letters.

Substitute an actual request ID for 7.

```sh
tmail --json inbox
tmail read 7
tmail reply 7 'Ready'
tmail thread 7
tmail sent --after 7
```

A request stays pending when read. Reply once before expiry. A notice
needs no reply. Give a request an absolute RFC 3339 deadline with
`--deadline`. Use `--after` with the last letter ID until a page is empty.
Lists include closed and read mail. See [delivery semantics](../architecture/messaging.mdx).
