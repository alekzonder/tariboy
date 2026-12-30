# Settings search integration

Keep Preferences, Settings for, scoped search, All settings, keyboard shortcuts, history and existing rail unchanged. Add a Modules group between Configuration and Management for the selected server. Use the same section heading and daemon-row treatment for Library and subsequent configurable modules.

- Match module, section, label, hint and qualified key using the existing search rules. Use schema metadata only. Include module-only matches even when no daemon field matches.
- Preserve the existing per-server result order and management links. Add matching editable module rows after the daemon configuration results for each server. In All settings show the server header once per group. Resolve the current workspace first, then the first containing workspace. Include each server once.
- Count actual matching fields per available server schema. Unavailable snapshots may leave search incomplete. Retain the existing incomplete and no-match states.
- Preserve inline editing, hint, key, validation and Show in section action. Clear search and reveal the field under its owning server. Focus the row if disabled. Namespace field IDs by server, module and key.
- Share drafts between search and full section only within one server and module. Preserve native review footer behavior. Name the affected module in review and restart actions. Never submit module edits to the daemon configuration endpoint or restart the daemon for a module edit.

Reviewed ui/workbench/daemon/preferences.tsx and daemon.tsx. This supersedes any broader navigation changes in the first UX notes.
