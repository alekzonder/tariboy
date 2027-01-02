# Developer image implementation plan

**Goal** — Run direct requests and assigned Goals with the original upstream skills.

**Spec** — [Developer image design](../specs/2027-01-02-developer-image-design.md)

All paths are relative to next/. Keep the existing Mail and Tasks grants,
leave workflow out and keep Library's reviewed builds local.

## Git sources

- [x] Reproduce the missing resolver in core/internal/image/store_test.go with
  a disposable Git repository and a private home.
- [x] Connect the next imagekit source resolver to path builds in
  core/internal/image/store.go. Use tariboy-skills-lock.json for remote pins.
- [x] Test a rebuild without Git, checked-in pins on read-only sources and
  explicit dependency updates with the imagekit tests.

## Developer

- [x] In store/images/developer/Tariboyfile.yaml inherit basic-with-tasks,
  add five local skills and select 17 Git directories. Generate the lock by
  building the image. Keep the four upstream repositories out of store/skills.
- [x] In instructions.md set publication, worktree and delegation rules for
  all skills. Keep direct requests independent of Tasks. Test the routing
  scenarios in evals/README.md by inspecting the role and mode instructions.
- [x] Document prerequisites, updates and delivery. Run
  `bash scripts/shared-images-test.sh --developer` for the real Git build,
  prompt delivery, 24 skills and inherited grants.
- [x] Run `make check` with private paths before updating the pull request.
