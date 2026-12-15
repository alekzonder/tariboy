---
title: assessments
description: Let an assessor agent record an immutable assessment of an iteration or a task through its tools socket.
sidebar:
  label: assessments
  icon: clipboard-check
---

`assessments` lets an agent record an assessment. An assessment is an
immutable record of how well another agent did the work of one iteration or
one task: three axes with a score and the violations found. It is an optional
capability. The official `basic` image does not include it.
The bundled [Assessments module](/architecture/modules#the-assessments-module)
serves both assessment records and metrics.

## Capability surface

Inside the agent, `tariboy assessment` uses `$TARIBOY_TOOLS_SOCKET`:

```bash
tariboy assessment add --file assessment.json
tariboy assessment add --file -        # read the JSON from standard input
tariboy assessment ls --iteration ITERATION-ID
tariboy assessment show as-20261102T081853Z-000001
```

`add` sends a JSON object of up to 1 MiB to `POST /tools/assessment/add`.
Only an agent with `assessments` can call that route. Without it, the route
returns `404 plugin_disabled`. The reads `GET /tools/assessment/ls` and
`GET /tools/assessment/show/{id}` are open to every agent. The capability
packages no skill and needs no runtime placeholder. The image's own skills
tell the agent how to assess.

The JSON object of `add` has these fields:

```json
{
  "rubric_version": "rubric-1",
  "iteration_id": "tariboy-dev-20261102082326-1",
  "task_key": "DEV-1",
  "summary": "Followed the process. Skipped one test.",
  "axes": [
    {"axis": "image_process", "verdict": "scored", "score": 80, "note": "one skipped test"},
    {"axis": "role", "verdict": "not_applicable"},
    {"axis": "task_fit", "verdict": "scored", "score": 95}
  ],
  "violations": [
    {"axis": "image_process", "description": "Skipped the failing test",
     "quote": "the test is not needed",
     "evidence": {"kind": "transcript", "iteration_id": "tariboy-dev-20261102082326-1", "locator": "event 42"}}
  ]
}
```

Give `iteration_id`, `task_key` or both. The evidence kind is `transcript`
(with `iteration_id` and `locator`), `task_event` (with `task_key` and
`sequence`) or `script_run` (with a `run_id` that starts with `srun-`).

The gateway supplies the agent and current iteration from the tools socket.
Client headers and JSON fields cannot choose the author or image snapshots.
Without a current iteration, `add` returns `409 no_iteration`. Assessments
reads the iteration images from the core. When you supply a task key, it
also asks Tasks for the canonical key and workflow snapshot. If Tasks is
unavailable, that write returns `503 module_unavailable`. You can still
assess an iteration alone.

After validation, the module writes the record, axes and violations in one
transaction in `assessments.db`. See
[State model](/architecture/state-model#assessments)
for the link rule, validation window and retention.

## Latest assessment

A reassessment of the same iteration or task adds a new record. The earlier
record stays. By default, `tariboy assessment ls`, `GET /tools/assessment/ls`
and `GET /api/assessments` return only the latest record of each iteration
and each task. The filters and `--limit` apply after that choice. Thus `ls`
never shows a replaced record, also with `--assessor`.

To get every record, give `--history` to `tariboy assessment ls`, or
`history=true` to the routes:

```bash
tariboy assessment ls --iteration ITERATION-ID --history
```

`tariboy assessment show ID` shows any record, also a replaced one. Metrics
use the same rule, see [Metrics](/architecture/metrics#latest-assessment).
The order that selects the latest record is in
[State model](/architecture/state-model#assessments).

## Operator access

Operators read assessments with `tariboy assessment ls` and
`tariboy assessment show ID`, or with `GET /api/assessments` and
`GET /api/assessments/{id}`. The operator API and the operator CLI cannot
write an assessment: `tariboy assessment add` without
`TARIBOY_TOOLS_SOCKET` exits with code `2`.

`tariboy assessment --help` works offline. If the module is disabled or
absent, operator routes return 404. Agent reads and authorized writes return
`503 module_unavailable`. An enabled module that cannot start returns 503
on both sockets. See [Support](/support#assessments-and-metrics).

## Related reference

- [Agent tools](/binaries/agent-tools)
- [Operator CLI](/binaries/operator-cli)
