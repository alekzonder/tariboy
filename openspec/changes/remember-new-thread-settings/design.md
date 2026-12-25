# Design

## Context

In `next/ui/workbench/studio.tsx`, New thread opens `Launch`. Its `SessionChoices` in `ui/features/threads/session.tsx` uses component state and also serves existing thread settings. A new directory changes the component key. The separate registered `CreateThread` form in `create.tsx` has its own field state. Ordinary server preferences in `ui/runtime/preferences.ts` live in memory. The runtime already persists profile-scoped strings in IndexedDB and invalidates stale profile access.

In `next/internal/cli/tui_forms.go`, ordinary creation starts with an empty form and a directory default. The bound-thread flow passes explicit defaults. The TUI distinguishes the opening snapshot used for discard prompts from the initial values used to construct command arguments. See [the proposal](proposal.md) for motivation.

## Goals / Non-Goals

**Goals**

Keep form defaults local, deterministic across restarts and safe to restore across asynchronous capability checks. Preserve the existing request format and field validation in each client.

**Non-Goals**

No synchronization, daemon storage, new RPCs, import of thread history, or preference changes for agents, existing threads, forks or scripted CLI calls. Leave execution mode, directory, title, harness options and message drafts under their existing owners.

## Decisions

### Store explicit choices by harness

Use one last harness identifier and a map from harness identifier to optional `model`, `effort` and `permission_mode` strings per scope. Use the existing client defaults for missing fields. A cleared field removes its previous override. Preserve the literal permission choice `default`, which differs from an omitted policy. Changing a model keeps the harness's effort subject to current validation. A per-model or per-directory map would fragment the requested history.

Update only the accepted field and the active harness. Accept picker selections immediately and typed values when the control commits them. Ignore intermediate keystrokes, cancelled edits and passive initialization. A choice on the automatically selected harness also records that harness. Saving at creation would lose choices on cancellation. Switching harness replaces all three dependent fields from its own entry or first-use defaults.

### Use the existing browser profile boundary

Share the creation preference logic between `Launch` and the registered creation form. Keep it outside the directory-keyed controls and pass resolved values and change callbacks into the creation path only. Keep the existing thread editor independent. Directory changes still trigger fresh capability checks.

Use the SDK's server-scoped persistent string path (`usePreference` with `draft: true`) with a dedicated, versioned key for the JSON preferences, separate from `newThread/<workspaceId>` and thread draft keys. This reuses the verified profile prefix, cleanup on logout, revocation or registration removal, and memory-only fixture behavior. Share across workspaces for the same verified registration. Workspace local storage lacks account isolation and the transient connection ID changes across reloads.

Keep browser reads and writes scoped to the current profile. Merge edits made during initial loading with the stored map so newer choices win and untouched harnesses survive. Use a scoped read/merge/write in the existing runtime storage path if loading overlaps a write. Never persist an automatic fallback. Keep a storage warning independent of the thread creation result.

### Keep terminal settings private and local

Use the resolved CLI context and stable target (local base or remote endpoint) together with the existing `daemon.identity` installation and principal IDs. Use a private JSON file per scope under the OS user configuration directory, separate from credentials and daemon data. Derive a filesystem-safe name from the scope without embedding credentials or raw paths. Write a private temporary file in the same directory and atomically replace the previous file. Keep writes ordered so rapid selections survive immediate exit. A process-only workspace cache would lose the last choice on restart.

Use the TUI's existing asynchronous RPC and page lifetime checks. Reject late restores for closed forms, changed identities or newer edits. Apply defaults to the creation values before recording the opening snapshot. Leave the patch baseline empty so unchanged restored values reach the create command. Explicit prefilled values, including blanks, take precedence. Update preferences from accepted field changes in `tui_forms.go` and `tui_choices.go`, including picker and keyboard paths. Preserve existing discard behavior for the proposed thread.

### Validate before reuse

Use existing harness discovery and inspection plus the TUI mode catalog and permission resolution. If a saved harness is unavailable, fall back to normal selection for that client. Never transfer its settings to a replacement. Keep custom model and effort values editable because suggestion lists are incomplete. Recheck permissions when relevant capabilities change. Display a supported saved policy, including `full-access`, before submission. A rejected or unverified saved policy cannot be sent. Require an explicit replacement for an unsupported mode instead of silently choosing another.

## Risks / Trade-offs

- **Elevated access persists across projects** → Show the restored policy in the form and document how to change it. Never infer elevated access from an automatic default, another profile or an existing thread.
- **Missing identity or corrupt storage** → Use session-local state isolated to the active connection when identity is unavailable. Validate stored shapes and field types, ignore corrupt entries, and surface write failures without logging values or blocking manual creation.
- **Delayed results** → Check profile, harness, mode and current edits before accepting a restore or inspection result. Prevent an earlier response from enabling a stale permission mode.

## Migration Plan

Start with ordinary defaults on first use. Both clients create local records on accepted changes. Older clients ignore these records on rollback. No data migration or server rollout is required.
