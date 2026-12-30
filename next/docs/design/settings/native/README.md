# Settings · 0.1.1

The supplied recording is the baseline. The alternate shells in 0.1.0 are withdrawn. Product routes, styles and server behavior remain unchanged.

| Recording | Existing behavior to preserve | Module addition |
|---|---|---|
| 0–5 s | Library → Settings → Interface → Default → Local | Keep this entry sequence. A source error may link directly to the setting on that same server. |
| 5–9 s | Connection, left Configuration index and scroll to Logging | Keep Configuration and Management intact. Add a Modules group of configurable modules on the server. |
| 9–12 s | Search settings above the reader, scoped to Default / Local | Search module name, field label, help and key in the same box. |
| 12–16.88 s | The three tracing fields are editable. A diagonal arrow goes to the original row. All settings is optional. | Use identical field rows for modules. Group by owner, count visible fields and keep each change on its own server. |

## Decisions proposed for later development

- List modules that declare settings on the selected server. Do not infer this list from client extensions. Keep the existing layout for servers without configurable modules.
- Prefer one group per module with its normal display name. Include the group name and server on a cross-server result. Searching “tracing” must continue to find the three Logging rows in the example with no module matches.
- Treat drafts as belonging to the authenticated server and owner. Preserve drafts when navigating or clearing search. In a combined search, review and save per owner. Only a Library restart applies its saved changes.
- Limit new directory sources to the Library folder by default. Turning this off keeps real absolute directories, symlink checks and requested write checks. A review names the server and warns about writable sources. Existing sources require a policy decision before implementation.
- Permission checks, revision conflicts, read-only secret handling, partial results and unavailable modules belong in the detailed design. Do not query secret values for matching.
