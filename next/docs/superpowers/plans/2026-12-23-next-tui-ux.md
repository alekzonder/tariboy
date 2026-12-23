# Next workspace usability and release plan

Build from main in a separate worktree. Keep command forms available in Ctrl+K.
Use focused failing tests first. Test locally only with a private HOME, base,
runtime and tmux socket.

1. Make F2 and F6 follow focus, including a changed form and a moving list.
   Keep rejected prompts in the editor and distinguish uncertain delivery.
   Identify concurrent permission requests by command and reject stale choices.
2. Run context actions with known IDs directly, guard cancellation, keep
   destructive confirmations and expose a shortcut for the current turn.
3. Render Codex exec replies, distinguish live terminals, improve tool
   detail and preserve selection and reading position. Respect redaction.
4. Simplify creation, grouping, defaults, warnings, access descriptions
   and validation. Preserve search and keyboard and mouse controls.
5. Compact the sidebar, distinguish similar names, separate input and
   notifications, keep shortcuts whole and improve history and diagnostics.
6. Verify Go tests with race detection, make check, terminal workflows
   and documentation. Review the diff, open a PR and rebase merge after CI.
7. From merged main bump the next minor with scripts/set-version.sh.
   Verify full-check, published consumer and version flags. Rebase merge
   the green release PR and tag that commit. Check both archives, metadata,
   installer, checksums and stable Latest before the managed server update.
   Check active work and verify the installed programs and daemon afterwards.
