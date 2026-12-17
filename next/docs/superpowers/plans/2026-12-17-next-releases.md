# Next releases Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Publish next-v0.900.0 from Actions and activate its Linux server in the operator's home.

**Architecture:** Keep distribution outside core. A local Go updater validates downloads and switches complete installations. A thin bootstrap extracts the verified CLI and calls the same installer. Native Actions jobs independently exercise both published architectures before a separate job writes the prerelease.

**Tech Stack:** Go 1.26.3, Bash, Python 3 for packaging tests, GitHub Actions and gh.

**Spec:** ../specs/2026-12-17-next-releases-design.md

## Global Constraints

Only next/ and the dedicated workflow. No UI, Desktop, Android, tbox or module in the release. Preserve stable Latest. No live state during tests. Linux x86_64 and aarch64. Format 1. Four programs tariboy, tariboyd, tariboy-mail and tariboy-shim. No global module links. Commit only scoped files after reviewing diffs. Tasks 1–3 have independent file ownership and can run concurrently against the following contracts.

## Review Focus

- A later page has 0.900.10 while page one contains 0.900.9 and unrelated tags.
- Archive paths or symlinks attempt to escape staging.
- Process interruption between current replacement and daemon confirmation.
- Changed configuration or another managed instance makes restart ambiguous.
- A draft or tag mismatch must never replace stable assets.

## Shared contracts

All paths relative to next/. release.json is a JSON object with channel "next", version "0.900.0", tag "next-v0.900.0", commit (40 lowercase hex), format 1, archives (object keyed by linux-x86_64 and linux-aarch64 with name and size in bytes). SHA256SUMS covers install.sh, release.json and both archives. Tar members have bare program names. install.sh VERSION downloads the four relevant files or checks its own digest when supplied, extracts only tariboy into a private directory and invokes tariboy _install VERSION DIRECTORY. DIRECTORY contains release.json, SHA256SUMS and the selected compressed archive. No daemon is started by bootstrap.

### Task 1. Release source and verification
- [ ] Add internal/release/source_test.go tests for pagination, stable and draft filtering, invalid hashes, duplicate and malicious archive entries and size overflow. Run go test ./internal/release and confirm failure.
- [ ] Create internal/release/source.go and archive.go. Export Latest(ctx context.Context) (string,error), Download(ctx context.Context, version, dir string) error, Extract(version, dir, dest string) error, Valid(version string) bool. dest exists and is empty. Use internal/version, HTTPS and bounded downloads.
- [ ] Run go test -race ./internal/release and commit when green.

### Task 2. Activation
- [ ] In internal/install/install_test.go simulate a foreign link, lock contention, a failed restart, recovery and retention. Verify failure with go test ./internal/install.
- [ ] Implement internal/install manager, transaction journal, validation and process inspection. Export Lock() (func(),error) and Apply(ctx context.Context, request Request, daemon Daemon) (string,error). Caller holds lock. Request fields Version, Directory string, Rollback, Cleanup bool, Keep int. Empty Version selects latest. Daemon interface Status(context.Context) (int,string,error), Stop(context.Context) error, Start(context.Context,string) error where string is the absolute target tariboyd path. Status returns PID, version and error. Verify actual process ownership. Use Task 1 contracts. Return active version.
- [ ] Run go test -race ./internal/install and commit.

### Task 3. Publisher and bootstrap
- [ ] Write scripts/release-test.sh exercising version mismatch, wrong hashes, foreign installation and bootstrap in temporary HOME. Confirm failure before changes.
- [ ] Add scripts/set-version.sh, install.sh, packaging scripts and ../.github/workflows/next-release.yml. Synchronize version 0.900.0. Exercise native smoke tests, five assets, draft and publication checks. Keep release permissions scoped. No root version change.
- [ ] Run bash scripts/release-test.sh and commit.

### Task 4. Local operator commands and integration
- [ ] In internal/cli and internal/cli/local test offline help, version bounds, cleanup arguments, changed configuration and rollback. Confirm failures with go test ./internal/cli/....
- [ ] Implement local dispatch and adapter. Verify running configuration using a digest of resolved settings. Serialize lifecycle and installation. Add operator instructions and an isolated upgrade test including recovery of active work.
- [ ] Run make -C next full-check, review the complete diff, commit and open a PR. Merge by rebase after green CI and review.

### Task 5. Release and operator deployment
- [ ] Tag the merged SHA next-v0.900.0. Watch Actions, inspect five assets and stable Latest. Check the published installer in an isolated HOME, run RPC, image, stub iteration and mail checks.
- [ ] Inventory managed links and live work. Only with no outstanding work stop the old daemon for actual deployment. Preserve old links and payload until success, run the published installer and explicitly start next. Verify identity, module list and CLI. On failure restore old commands and state. Remove only the confirmed obsolete installations and unused active data after acceptance. Preserve .bak.116.
