# Static agent images and iteration delivery

1. Reject runtime prompt entries in imagekit and OCI templates. Keep ordered static text, agent instructions and explicit per-run input. Update both image consumers.
2. Default to image grants on creation and reset grants on assignment. Preserve explicit revocations between assignments. Clear the persistent binding on a digest change while preserving scheduling and iteration history.
3. Use HarnessKit's native skill adapters for Claude Code and OpenCode in every execution mode. Give Codex and Cursor an absolute-path catalog on fresh starts. Keep MCP native and verify reassignment and resume.
4. Bind tmail current to the authenticated iteration. Require reply for requests and ack for notices, including replies. Store five delivery attempts per letter, retry after completion and back off on failures. Test restart, permission changes and late arrival.
5. Update basic, operator help and documentation. Run isolated Go tests, native adapter checks and make full-check. Inspect the diff, open a PR and rebase merge after checks.
6. From merged main prepare the next minor with scripts/set-version.sh, verify and rebase merge the release PR. Tag the merged commit, verify all five assets, checksums and stable Latest. Inspect active work before updating this server and confirm the installed CLI and daemon.
