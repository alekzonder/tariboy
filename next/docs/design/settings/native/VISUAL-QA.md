# Module settings · visual and keyboard checks

Used Playwright with Chromium 148 on isolated Storybook port 6020. Opened Library, Search and All settings separately at 1920×1080, 1440×900, 1280×800, 1024×768, 768×1024, 430×932, 390×844, 375×812, 360×800 and 320×568. Captured viewport and full page after fonts loaded. Examined three contact sheets, the 320px views and review dialog, plus Search at 1440px.

## Initial check

- No horizontal document overflow in the 30 cases. At widths of 390px or less the long demo query scrolls within the native input. At 320px a directory name breaks across lines. Prefer a short initial search term and wrap paths at separators.
- At both 1440 and 320 Ctrl K focused search. Unmatched text produced an empty state. A key query found one setting, then All settings exposed two. Space changed only the Remote checkbox. Review named Remote. Saving and restarting Remote left Local restricted. Jumping from Remote focused its checkbox. Escape cleared search.
- **P2** After keyboard activation of Review changes, Escape moved focus to the document body. Restore focus to the launcher. Reproduced at 320px and 1440px after waiting for dismissal.
- Nine scoped axe scans (Library, Search and All settings at 1440px and 320px plus each 320px review dialog) reported no violations on WCAG A/AA tags through 2.2. The keyboard issue was found separately.

These are mock-data checks. They do not establish full WCAG compliance or verify physical devices, screen readers, real permissions or server failures.

## Second pass

All 30 responsive cases and nine scoped axe checks reran on the revised preview. No measured overflow or automated violations. The 320px screens now show the complete query and paths wrap between segments. At 320 and 1440px Escape restored keyboard focus to the correct Remote review button after one animation frame. Search, remote-only editing, saving, restarting and jumping to the field passed again. No outstanding P0 or P1 findings.

**P3** At 320px the review comparison wraps over five lines in the right column, and the file icon sits above its caption. The text remains readable. Consider stacking the comparison below the field label on narrow displays.
