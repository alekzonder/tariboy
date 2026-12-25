# Proposal

## Why

Operators repeat the same choices each time they open New thread in the Web UI or TUI. In the Web UI, even changing the project directory can discard those choices before the first message.

## What Changes

- Remember the last harness and keep a separate model, effort and permission mode for each harness.
- Save every accepted choice immediately. Closing the form, discarding the thread or failing to create it leaves those preferences intact.
- Restore choices on reopening, after a client restart and when switching back to a harness. Keep them across directory changes on the same target.
- Keep the two clients independent. Isolate Web UI preferences by server and account and TUI preferences by CLI context and target identity.
- Show the restored permission mode, including an explicitly chosen `full-access`. Require a new selection if the saved mode is unavailable.
- Preserve first-use defaults and explicit values supplied by the existing “Create with these settings” flow.

## Capabilities

### New Capabilities

- `new-thread-form` — How operators configure and create a thread in the Web UI and TUI, including how the form restores previous choices.

### Modified Capabilities

## Impact

The change affects the Web UI Threads form and browser preference storage under `next/ui/`, the TUI forms and local settings under `next/internal/cli/`, their tests and operator documentation. It uses existing identity and harness capabilities. The daemon, RPC contracts, database, non-interactive CLI and existing thread settings stay unchanged.
