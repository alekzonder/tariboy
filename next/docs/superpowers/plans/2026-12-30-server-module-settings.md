# Server module settings

Approved baseline 0.1.1 is the existing server Settings view with editable module results.

1. Exercise schema defaults, private fields, revisions and invalid batches in libs/moduleproto/moduleconfig. Share validation and the atomic writer with the offline CLI.
2. Load Library's private config on startup. Test default confinement, explicit opt-out, symlinks, write checks and safe removal in libs/resourcekit and modules/library.
3. Add authorized daemon methods for verified installed packages. Check operator identity, instance, revision and disabled providers in transport tests. Regenerate clients, preserving minimum versions for older methods.
4. Integrate with Preferences and the current search. Test per-profile drafts, navigation from results, review and restart. Compare Chromium captures with the approved story.
5. Run Go, SDK and UI checks, document controls and submit the branch for review. Managed installation requires the intended changes on origin/main.
