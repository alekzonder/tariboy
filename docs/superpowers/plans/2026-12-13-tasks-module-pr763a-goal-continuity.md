# PR 7.6.3a — Goal delivery cooldowns Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal** — Honor every supported positive delivery cooldown and report the exact retry pause in seconds.

**Architecture** — Keep integer seconds from the agent view through the eligibility check and the audit request. Convert only a bounded remaining wait for the reconciler's single timer. Both ordinary sends and retries use the same clock comparison.

**Tech stack** — Go 1.26, SQLite, authenticated module API v1, fake clocks and timers.

**Spec** — [Goal continuity](../specs/2026-12-13-tasks-module-pr763a-goal-continuity-design.md), [stage 2](../specs/2026-12-08-tasks-module-design.md) decisions 95–98 and [roadmap](2026-12-11-tasks-module-continuation.md).

## Global Constraints

- Branch `tasks-module-goal-cooldown` from `2ad9d195`, reviewed main after PRs 7.6.1 and 7.6.2a/b. Follow AGENTS.md and Semble. Use independent temporary `TARIBOY_BASE_DIR`, `TARIBOY_RUNTIME_DIR`, `TARIBOY_HTTP_ADDR=127.0.0.1:0`, `storetest.Open(t)` and short sockets. Never use live state or listeners.
- Keep embedded Tasks running with modules on and off, 0/1/0 boundaries, ordinary cooldown default 60, both 64-row histories and their orderings, letter bytes, idempotency, operator and module contracts, policy halt, adoption, audit ordering and timer generation checks. No change to customer wait timeouts, storage, permissions, processes, generated files or version.
- After each GREEN run affected packages with `go test -p 2 -count=1` and the focus with `-race -p 1 -count=1`. Inspect the full staged diff and run `git diff --cached --check` before each commit. No trailers.

**Review focus**

- An ordinary pass must check the owned timestamp, the projected fallback for an absent row and the newest Goal letter when the timestamp is empty.
- A deadline with fractional seconds remains closed one nanosecond early, even after 300 years.
- A clock rollback and a maximum positive cooldown cannot wrap a remaining wait.
- A nearer deadline can displace an armed long wait. A late callback cannot authorize delivery.
- A due retry must produce one positive exact `pause_s`, including when the configured cooldown exceeds 600 seconds.

---

### Task 1 — Compare the time since the last delivery

**Files** — Modify `internal/modules/tasks/goal_store.go`. Create `internal/modules/tasks/goal_cooldown.go` and `internal/modules/tasks/goal_cooldown_test.go`. Reuse `goal_redelivery_test.go` fixtures.

**Interfaces** — Consume `(*GoalStore).GoalDeliveryAllowed(ctx context.Context, mailroom tasks.Mailroom, view modproto.AgentView, now time.Time) (bool, error)`. Produce `cooldownWait(start, now time.Time, seconds int) time.Duration`, returning zero when due and a positive, possibly chunked, wait otherwise.

- [ ] Write `TestGoalDeliveryCooldownSources` with `newRedeliveryFixture`. Independently seed an owned time with a divergent projection, no row with a projected time, and an empty time with a closed or dead Goal letter. Assert no write on any read. Build deadlines with Unix seconds, independent of production arithmetic.

```go
// TestGoalDeliveryCooldownSources, on a 64-bit host, for each source at start.
seconds := int64(10_000_000_000)
if strconv.IntSize < 64 { t.Skip("requires a 64-bit cooldown") }
view.GoalDeliveryCooldownS = int(seconds)
due := time.Unix(start.Unix()+10_000_000_000, int64(start.Nanosecond())).UTC()
for _, now := range []time.Time{start.AddDate(0, 3, 0), due.Add(-1), due, due.Add(1)} {
    allowed, err := f.r.store.GoalDeliveryAllowed(t.Context(), f.core, view, now)
    if err != nil || allowed != !now.Before(due) { t.Fatalf("%v: %v, %v", now, allowed, err) }
}
```

- [ ] Run `go test -count=1 ./internal/modules/tasks -run '^TestGoalDeliveryCooldownSources$'`. Expect early permission after three months from the duration conversion. Check the baseline with no prior time or letter, an open letter, and malformed stored time.
- [ ] Implement `cooldownWait`. Subtract canonical instants' Unix seconds. Normalize the nanosecond difference into [0, 1 second) by borrowing one whole second when negative. Compare elapsed whole seconds to the configured interval. Before subtracting elapsed from the interval, handle a negative elapsed value that would overflow the subtraction. With `nanos` the normalized fractional elapsed nanoseconds and `remaining` the positive difference of whole seconds, compute `(remaining-1)*1e9 + (1e9-nanos)`. Before multiplication compare `remaining-1` to `(math.MaxInt64-(1e9-nanos))/1e9` using integer variables. Return a 24-hour chunk on either overflow. Convert the checked value exactly. Avoid a saturated `Time.Sub`, `UnixNano` across centuries, and adding the entire interval to either timestamp.
- [ ] Replace only the final duration comparison in `GoalDeliveryAllowed`. Add `TestCooldownWait` for 1, 60, 600, 601, 9223372036, 9223372037, 10000000000 and `math.MaxInt` where representable. Cover rollback, equal and differing fractional parts, a 1 ns remainder and `math.MaxInt64` nanoseconds exactly. Use runtime conversions with a word-size check for the large settings.

```go
if got := cooldownWait(start, start.Add(-1), math.MaxInt); got <= 0 { t.Fatal(got) }
if got := cooldownWait(start, start.Add(time.Minute-1), 60); got != 1 { t.Fatal(got) }
```

- [ ] Run `go test -count=1 ./internal/modules/tasks -run 'Cooldown|GoalDelivery'`. Expect PASS. Commit `Compare Goal delivery cooldowns without converting unbounded seconds`.

### Task 2 — Schedule and audit failed-iteration retries

**Files** — Modify `internal/modules/tasks/{goal_redelivery.go,goal_redelivery_test.go}`, `internal/daemon/module_redelivery_test.go`, `docs/docs/architecture/iteration-loop.mdx` and the roadmap. Verify `internal/modules/tasks/goal_reconciler.go` and `internal/loop/goal_redelivery_test.go` unchanged.

**Interfaces** — Consume Task 1's `cooldownWait`, existing `(*Reconciler).armRedelivery(due time.Time)` and `modproto.RedeliveryAuditRequest.PauseS int`. Replace internal duration-valued `FailureStreak.Cooldown`, `Due()` and `redeliveryPause` with `CooldownS int` and `redeliveryPauseSeconds(cooldownS, n int) int`.

- [ ] Add `TestRedeliveryLongCooldown`. Set the stored cooldown to 10000000000. Seed a failed newest iteration directly with `seedIteration`, **without** a previous delivery, open mail or any blocking key. Explicitly seed the selected key in the owned row and verify no Goal letter of any reason appears before the deadline. Advance three calendar months and reconcile. Assert the timestamp stays empty until due and changes exactly once. Repeat at one nanosecond before the deadline, exactly at it and one nanosecond later. Repeat with a later ordinary delivery whose separate cooldown still applies when the failure pause expires.

```go
// TestRedeliveryLongCooldown, after the early pass
if f.retries() != 0 || len(f.audit.all()) != 0 { t.Fatal("early retry") }
if got := f.timers.armed[0]; got != 24*time.Hour { t.Fatal(got) }
// After repeated passes at and beyond the first eligible instant
if f.retries() != 1 || len(f.audit.all()) != 1 || int64(f.audit.all()[0].PauseS) != 10_000_000_000 {
    t.Fatal(f.audit.all())
}
```

- [ ] Run `go test -count=1 ./internal/modules/tasks -run '^TestRedeliveryLongCooldown$'`. Expect a premature retry despite Task 1. The failed iteration and last delivery are distinct clocks.
- [ ] In `failureStreak` retain the view's integer seconds. Double only while the pause is below 600 and fewer than `n-1` doublings have occurred. Return `max(c, min(pause, 600))`. In `redeliver` compute that once and use it in `cooldownWait(streak.LastEnded, now, pauseS)` and the audit. For a positive wait call `armRedelivery(now.Add(wait))` and return. Every callback only signals a pass. Preserve the existing one-second unreachable retry, one-minute scan, earliest timer replacement, cancellation, duplicate checks, mark before projection and best-effort audit after the mark.
- [ ] Update `TestFailureStreak` and `TestRedeliveryPause` to assert seconds. Extend `TestReconcileRedeliveryArmsTimer` for a 24-hour chunk displaced by a 60-second pause, a late first callback, cancellation and reconciling after restart with changed settings. Check the ordinary pauses 60, 120, 240, 480, 600, 600 and the same large settings as Task 1 with 64 failures.

```go
if redeliveryPauseSeconds(math.MaxInt, 64) != math.MaxInt { t.Fatal("shortened cooldown") }
if redeliveryPauseSeconds(1, 64) != 600 || redeliveryPauseSeconds(601, 64) != 601 { t.Fatal("wrong bound") }
```

- [ ] In an isolated variant of `TestRedeliveryAuditOnPrivateSocket` with independent event count and sequence assertions, post the above due request through the real authenticated client and check the raw audit JSON with `json.Decoder.UseNumber`. Require `pause_s` exactly `10000000000`, a single entry per attempt, no emitted hint and the existing status/ID. In a module test wire the fixture’s audit callback to the authenticated client using a real host-issued embedded token and assert the due request reaches the API. Keep existing failure, lost reply and shutdown cases.
- [ ] Explain the elapsed-time comparison and timer chunks in the retry section. Record the original Linux failure, new regression and remaining PRs in the roadmap. Run `go test -count=1 ./internal/{modules/tasks,loop,daemon,moduleapi,modkit} -run 'Cooldown|Redeliver|GoalDelivery|FailureStreak'`. Expect PASS. Commit `Preserve retry seconds through Goal scheduling and audit`.

## Integration and landing

- [ ] Run `go test -p 2 -count=1 ./internal/{agent,store,loop,daemon,commands,moduleapi,modkit} ./internal/modules/tasks/...`, then `. "$HOME/.cargo/env"` and isolated `make check`. Apply AGENTS.md full verification if the diff reaches E2E, packaging or Desktop behavior. Expect no changed snapshot, public output, permission, prompt or boundary count.
- [ ] Review `git diff 2ad9d195` and `git diff --check 2ad9d195`, resolve findings and repeat affected checks. Follow the authorized PR workflow, checking both CI jobs on the reviewed SHA before rebase merge. Record the actual merged base for PR 7.6.3b. No release. Rollback to 7.6.2b keeps the database compatible and reintroduces the overflow.
