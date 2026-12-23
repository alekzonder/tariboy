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

Inherit the [basic image](../images/index.mdx#static-prompts) or declare
the `mail` capability, include `store/skills/mail` and instruct the agent to
load that skill at the start of every iteration. The skill runs `tmail current` first.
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

## Configuration

Set any of these defaults under `mail` in the daemon's `config.yaml` and
restart the daemon. Counts and durations must be positive. Sizes accept
bytes or units such as KB and KiB.

```yaml
mail:
  max_queue_size: 100
  max_message_size: 32KiB
  batch_size: 10
  max_batch_size: 64KiB
  page_size: 100
  max_result_size: 768KiB
  max_attempts: 5
  retry_delay: 30s
  error_max_attempts: 20
  error_retry_delay: 1m
  error_retry_max_delay: 30m
```

### Queue and delivery

Each agent queue counts pending requests and unread notices, including
replies. Operator and module mailboxes have no queue count limit.
At capacity, a new send fails for all recipients and a failed reply leaves
the request pending. Retrying an existing delivery key takes no extra slot.
Expiration closes the request even when its deadline notice must wait for
space. Reducing the limit preserves existing mail.

The message limit counts UTF-8 bytes of subject and text together.
Replies inherit the subject. The batch byte limit must allow one message.
Each iteration takes eligible letters in ID order until either batch limit
would be exceeded. For example, three 20 KiB messages fit into 64 KiB.
Later messages keep their attempts. An older letter larger than the new
batch limit travels alone.

### Retries

Each assigned letter has two independent counters. A completed iteration
without a reply or acknowledgment consumes one ordinary attempt, even if
the agent skipped `tmail current`. The next attempt waits `retry_delay`.
A failed launch, failure, timeout, cancellation or lost run consumes one
error attempt instead. The delay doubles for each error on that letter,
starting at `error_retry_delay` and stopping at `error_retry_max_delay`.
Both counts and the scheduled retry survive restart.

Reaching either limit stops automatic wakes for that letter. It remains in
the queue and can still be handled in another run through `tmail inbox`.
Answered, expired and closed requests and acknowledged notices stop waking
the agent.

### RPC pages

`page_size` limits history and current entries per RPC page. `max_result_size` bounds compact JSON,
including escaped text and metadata. The daemon requires 1 KiB of space
for the RPC envelope inside the 1 MiB frame. Sends reserve another 1 KiB
within the result for later status changes and deadline notices.
A send whose complete result exceeds the budget rolls back. Reduce the
recipient count or text. Listing returns the prefix that fits. If one
stored letter cannot fit, increase the result limit. `tmail current` fetches
successive pages automatically.

History includes closed and read mail. Continue with `--after` and the
last letter ID until a page is empty. See [delivery semantics](../architecture/messaging.mdx).
