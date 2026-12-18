# harnesskit

A standalone Go client for one native session per process on Linux or macOS.
Use a trusted project, an absolute working directory and a private environment.
The client starts only the commands below, with no shell or terminal.

| Harness | Command | Protocol | Verified proxy version |
| --- | --- | --- | --- |
| codex | `codex app-server` | App Server | 0.178.0 |
| claude | `claude -p` | bidirectional stream-json | 2.1.346 |
| opencode | `opencode acp` | ACP v1 | 2.5.1 |

`Inspect(ctx, name)` checks the caller's PATH and reports the schema.
Capabilities that need a handshake start as `unknown`. An unverified Codex
version retains unknown status for restore, history, steering and permissions. Use
`session.Capabilities()` after opening. A nil Env inherits the parent
environment. An explicit Env replaces it and must include an absolute PATH
entry for the selected binary. Env and Proxy come from the trusted host and
are excluded from JSON. Never log the config, environment or conversation.

```go
s, err := harnesskit.Open(ctx, harnesskit.Config{
    Harness: "codex", CWD: project, Env: env,
})
if err != nil {
    return err
}
defer s.Close()
if err := s.Send(prompt); err != nil {
    return err
}
for event := range s.Events() {
    switch event.Kind {
    case "permission":
        if err := s.Respond(event.PermissionID, "deny"); err != nil {
            return err
        }
    case "done", "error":
        return handleResult(event)
    }
}
return harnesskit.ErrClosed
```

Open uses ctx for setup. The owner calls Close to end the process group.
Record `s.ID()` and pass it as SessionID with the same harness and cwd to
resume. A failed restore never starts a replacement. Only ErrSessionLost
confirms missing native context. Preserve the binding for other failures. Send waits for the
Codex turn ID or a successful write to Claude or ACP. Errors can arrive later.
During generation Send binds to the active Codex turn or uses the advertised
ACP steering extension with idle behavior `promptRequired`. A busy or
rejected request never becomes a new turn. Use Steer(requestID, text) for
an iteration clarification. It rejects stale IDs and idle sessions. Cancel requests interruption.
Respond accepts a pending one-use ID and a choice from its event.

One consumer should drain Events. Sequence numbers start at one per process.
The 128-event buffer discards the oldest entry on overflow. After a gap,
use Snapshot() to recover the active request ID and pending permissions,
including action categories and choices, then check history when available.
Raw commands and tool titles can contain secrets and are omitted. RequestID is a Codex turn ID or the local Claude or ACP
prompt request ID. History pages through Codex items or uses session/load
on the idle ACP owner, separating replay from live events. ACP replay
may lack request IDs. Events omit raw frames, stderr and thought chunks.
Tool events report identifiers and state. Treat all text as private.
A frame is limited to 16 MiB. Control calls and writes time out after
30 seconds. The owner sets its own generation deadline and closes the
session if cancellation stalls. Check history after a disconnect or timeout
before deciding how to proceed. No delivery is retried.

For Claude and ACP errors, only `rejected` signals explicit request validation
failure before any output. Treat `failed` after output, `uncertain` for
ambiguous failures and `disconnected` as unsafe to resend automatically.
The native stop reason `refusal` is a completed response.

## Claude Code

Install the native `claude` executable. Open assigns a UUID with `--session-id`
before the first prompt and uses `--resume` for an existing UUID. Initialization
checks the CLI version and permission mode. Unverified releases can only open
fresh sessions with native defaults and no proxy. Model aliases and available
effort levels from initialization are hints. The provider can reject a request.
Choose default, plan, acceptEdits or dontAsk for permission_mode. The adapter
forwards tool approvals over stdio. Cancel sends an interrupt and clears
pending approvals. Claude has no verified turn-bound steering, so Send
returns ErrBusy during generation.

History reads the native JSONL file for that UUID under the project's
directory in `$CLAUDE_CONFIG_DIR/projects` or `$HOME/.claude/projects`.
Keep the same home and project path. Very long project paths with hashed
directory names are unsupported. Reads during a write can be incomplete.
A missing file alone does not confirm session loss. Only an explicit
missing-target response for the requested UUID confirms it.

## Settings and routing

Omit model, effort and permission_mode to use native defaults. ACP uses
advertised configuration choices, applying model before effort. Codex
checks explicit effort against model/list. Its optional harness_options
sandbox takes read-only, workspace-write or danger-full-access.
It conflicts with yolo (danger-full-access, never ask) and approve-for-me
(workspace-write, on-request, auto_review). Unknown options fail validation.
Settings apply at Open.

Without Proxy the harness uses its own authentication. For managed access
set Proxy.BaseURL to a private HTTP lease on numeric loopback ending in
/v1. Proxy mode requires a verified version from the table. Codex receives
a Responses provider over stdio. Claude receives ANTHROPIC_BASE_URL without
/v1 and disables user, project and local settings sources in proxy mode.
OpenCode requires an unqualified model ID and receives an isolated
OpenAI provider and model selection through OPENCODE_CONFIG_CONTENT.
Use a clean HOME and trusted configuration. This routes model requests and
does not sandbox network traffic from tools.

## Verification

Run `go test ./...` and `GOWORK=off go test -race ./...` here.
Tests use local process doubles. Linux probes on 2026-12-17 and 2026-12-18 used temporary
homes, dummy keys and a controlled loopback upstream. Each listed version
returned streamed text, restored the same native ID after close and read
one then two answers from history. Codex used gpt-5.5 with low effort and
approve-for-me. Claude used opus with low effort and plan mode on a PATH
containing only the native executable. Additional probes exercised tool
approval, denial, interruption and provider rejection. OpenCode
used gpt-5.4 and gpt-5.5 and routed both the prompt and title requests. OpenCode
returned promptRequired for an idle steering request.
A separate run with Proxy unset reached the same test server using each
harness's own configuration. Codex used a named provider in the temporary
home config. Setting OPENAI_BASE_URL alone did not establish that route.

Use `ReadHistory(ctx, config)` with a known SessionID when the session is
offline. Codex reads items without resuming. ACP requires exclusive access
during load. For an active session use its History method. Snapshot.TurnID
retains the native Codex turn ID after completion for history filtering.
