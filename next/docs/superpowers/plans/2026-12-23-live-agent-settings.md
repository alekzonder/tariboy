# Steering and live agent settings

Work in a separate next worktree. Exercise the TUI in tmux against a private
daemon with isolated home, base, runtime and model endpoint.

1. Reproduce rejected steering with Codex 0.179.0. Test the exact native
   turn ID and allow steering for this version. Wait briefly for a starting
   shim using status reads. Send once and retain the draft on failure.
2. Save valid edits during execution. Keep the current launch and its
   deadlines unchanged. Apply new grants on the next launch and enforce
   revocation immediately, including across restart.
3. Preserve a single persistent binding. Continue with new model, effort,
   instructions and timing. Verify Codex directory changes on resume. Keep
   the binding unused during fresh, exec and tmux runs.
4. If the harness, image digest or unsupported directory change prevents
   resume, show the reason. Reject manual launches before mail assignment
   and skip automatic launches without producing failed iterations. Restore
   the previous settings to resume the schedule. Only explicit reset may
   discard the session. Preserve guards for lost or uncertain delivery.
5. Exercise F6 and steering during a run, incompatible settings, restoration,
   restart, cancellation and scheduled work. Run focused race tests, native
   MCP checks, command generation and make check. Rebase merge after CI.
6. From the merged commit prepare next 0.916.0 with the version script,
   release notes and published module pins. Run make full-check and the
   standalone consumer against published dependencies. Merge after CI.
7. Tag the verified main commit. Verify both Linux packages, installer,
   manifest and checksums, and check stable Latest. Check active work on
   the server before managed update. Verify CLI, daemon and installed files.
