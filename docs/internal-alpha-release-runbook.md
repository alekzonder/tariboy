# Tariboy internal alpha release runbook

Release: `0.500.0`

## Ownership

- Release owner and incident lead: repository owner
  [`alekzonder`](https://github.com/alekzonder).
- Updater signing owner: `alekzonder`, who retains and securely backs up the
  permanent Tauri private key. Installed applications pin its public key, so
  rotation requires a separately planned release.
- Backup reviewer: a repository collaborator other than `alekzonder`, recorded
  as the second approver on the release issue before publication.
- Support intake: the repository issue system, restricted to non-sensitive
  summaries. Support ZIPs travel only through an approved internal channel.

The Git remote establishes the repository owner. It does not establish an
organization-specific artifact host or upload protocol.

## Release prerequisites

- clean `main` worktree at the reviewed commit;
- Apple Silicon Mac with macOS/Xcode tools, Go 1.26, Rust, Tauri CLI, Node, and
  `rg`;
- system `codesign`, `hdiutil`, `lipo`, `shasum`;
- Linux x86_64 and aarch64 payloads are checked for presence, ELF format, embedded version,
  and `VERSION` metadata; the macOS release gate does not execute them;
- every bundled set, including `darwin-arm64` for macOS SSH servers, carries a
  verifying `SHA256SUMS` and the source `remote-install.sh`;
- no production credentials in build environment or repository.
- confirmed secure ownership and backup of the permanent updater private key;
- GitHub Actions Secrets `TAURI_SIGNING_PRIVATE_KEY` and
  `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`, configured by the release owner.

## Set the release version

1. Decide the new version: use patch or minor based on everything landed since
   the previous release.
2. Run `scripts/set-version.sh NEW_VERSION`. It rewrites the allowlisted version
   files, writes `scripts/release-version.txt`, and regenerates
   `desktop/src-tauri/Cargo.lock` through Cargo.
3. Run the release gates:

   ```bash
   . "$HOME/.cargo/env"
   make desktop-version-check
   make desktop-lock-check
   go test ./scripts/...
   ```

4. Complete the build, package, and verification steps below.

After step 2, this runbook and other documentation may name artifacts, such as
the versioned DMG, that do not exist yet. That is expected pre-existing
behavior: the packaging step creates them.

## Build

```bash
git status --short
git rev-parse HEAD
. "$HOME/.cargo/env"
make desktop-mac
```

The target requires both updater signing variables, builds the `darwin-arm64`
binary set of the app, the three server archives (`make server-archives`)
and the SPA, creates ad-hoc-signed app and DMG bundles plus the Tauri updater
archive and signature, verifies signatures, and stages the DMG metadata. It fails
before packaging when either signing variable is missing. Ordinary `make desktop`
keeps updater artifacts disabled and does not require the release key.

```text
dist/releases/0.500.0/
  Tariboy_0.500.0_aarch64.dmg
  tariboy_0.500.0_linux-x86_64.tar.gz
  tariboy_0.500.0_linux-aarch64.tar.gz
  tariboy_0.500.0_darwin-arm64.tar.gz
  SHA256SUMS
  release.json
```

`tariboy_<version>_linux-x86_64.tar.gz`,
`tariboy_<version>_linux-aarch64.tar.gz` and
`tariboy_<version>_darwin-arm64.tar.gz` are the server payloads. An SSH host
downloads the archive of its platform when the desktop app installs or
updates it, and a Linux host also downloads it with `tariboy update`. The app
itself carries no server binaries, so a release without these archives cannot
install Tariboy on a server. Each archive holds the same fifteen programs as
the Desktop bundle, including `tbox`, `tariboy-module-scripts`,
`tariboy-scripts`, `tariboy-module-tasks`, `tariboy-tasks`,
`tariboy-module-assessments`, `tariboy-module-stores`, `tariboy-module-compose`,
`tariboy-module-scheduler` and `tariboy-module-groups`, plus
`VERSION`, `SHA256SUMS` and the fixed `remote-install.sh`. The artifact
gate extracts each one, checks those entries, their architecture, `VERSION`,
internal checksums, and that the installer matches the repository copy. It
also makes sure that the app bundles only the `darwin-arm64` set.

DMG creation intentionally uses Tauri's headless-safe mode. It skips Finder
AppleScript layout automation, so release packaging does not require an
Automation permission grant; the application, `Applications` link, signatures,
and artifact checks are unchanged.

When bundling fails, the target prints the disk image diagnostics report and
retries once with `DESKTOP_BUNDLE_VERBOSE=1`, which makes Tauri stream
`bundle_dmg.sh`'s own output. Read both reports before rerunning the tag
workflow: a leftover attached image, an exhausted disk, or a stuck
`diskimages-helper` is a runner fault, while a reproducible `bundle_dmg.sh`
error is a packaging defect that a rerun will not fix.

```bash
scripts/desktop-bundle-diagnostics.sh
```

Run the isolated desktop smoke separately before publishing; it is not part of
DMG packaging:

```bash
make desktop-smoke
```

Re-run the independent gate:

```bash
scripts/check-alpha-artifacts.sh dist/releases/0.500.0
```

The tag workflow then derives the generated `.app.tar.gz` filename, requires
its matching `.sig`, and runs:

```bash
release_version=$(cat scripts/release-version.txt)
python3 scripts/desktop-updater-manifest.py \
  "$release_version" PATH/TO/Tariboy.app.tar.gz PATH/TO/Tariboy.app.tar.gz.sig \
  "dist/releases/$release_version" desktop/src-tauri/tauri.conf.json
```

That command rejects missing, empty, malformed, mismatched, or unsafe inputs
before staging the updater pair and `latest.json`. It also rejects a signature
packet whose key identifier differs from the public key pinned in the supplied
Tauri configuration. This key-identity gate catches an accidental wrong signing
Secret; it does not cryptographically verify the archive. It appends both updater
assets to `SHA256SUMS` without dropping the DMG entries.

## Disposable-host acceptance

Run `scripts/remote-provision-smoke.sh` and `scripts/product-alpha-e2e.sh`
only on an authorized disposable Linux host with GNU coreutils `timeout`
and an empty, isolated installation. Both check the seven `tariboy-module-*` executables
and the Tasks client, then retry `ttasks list --limit 1 --json` with a
deadline. Daemon status can succeed before Tasks accepts reads. Product
alpha selects a free loopback port on the remote host and uses it for the
daemon and tunnel.

Expect eleven managed links including `ttasks`, `tmail` and `tscripts`.
None of the seven `tariboy-module-*` executables gets a link. Verify that a missing
module executable, Tasks client or required digest blocks activation.
Only explicit rollback to a different release can restore an earlier layout,
after checking the expected active version.

## Two-person review

The release owner and backup reviewer each verify:

- [ ] commit SHA in `release.json` is the reviewed `main` commit;
- [ ] artifact gate exits zero on Apple Silicon;
- [ ] `shasum -a 256 -c SHA256SUMS` exits zero;
- [ ] the release lists `tariboy_<version>_linux-x86_64.tar.gz`,
  `tariboy_<version>_linux-aarch64.tar.gz` and
  `tariboy_<version>_darwin-arm64.tar.gz` for server installs;
- [ ] release notes and known constraints match the artifact;
- [ ] support/rollback contacts and process are understood;
- [ ] a disposable-host product acceptance run is attached;
- [ ] no live user host or base directory was used for acceptance.

Both approvers record their GitHub usernames and timestamp on the release issue
before the release tag is pushed.

## Publication gate

After both approvals, push an exact tag whose version matches the release:

```bash
git tag -a v0.500.0 -m 'Tariboy 0.500.0'
git push origin v0.500.0
```

`.github/workflows/desktop-release.yml` validates the tag against
`internal/version/version.go` and `scripts/release-version.txt`, runs `make
desktop-mac` on `macos-15` and `make desktop-android` on `ubuntu-latest` in
parallel, and then, only when both succeed, creates the matching GitHub Release
as a draft with generated notes. The Android job requires the
`ANDROID_KEYSTORE_BASE64`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS`, and
`ANDROID_KEY_PASSWORD` Secrets and the `ANDROID_CERT_SHA256` variable (see
[Android release APK](docs/android-release.mdx)), verifies the APK signature and
certificate fingerprint, and adds `Tariboy_X.Y.Z_android-arm64.apk` with its
`.sha256`. A fixed macOS note precedes the generated notes: the build
is not notarized by Apple, and a blocked DMG is allowed through **System
Settings → Privacy & Security → Open Anyway**. Remove that note from the
workflow once releases are notarized. Repository checks are completed before the release tag is
pushed rather than repeated by the publication workflow. The workflow uploads
the versioned DMG, generated updater archive and signature, `SHA256SUMS`,
`release.json`, and `latest.json` using its job-scoped `contents: write` token,
then makes the draft public. A failed build, validation, or upload therefore
never becomes the latest public release. The signing Secrets are available only
to the build step.

After publication, a reviewer downloads the six macOS files into a new directory,
verifies `SHA256SUMS` and the APK's `.sha256`, checks that `apksigner verify
--print-certs` on the APK shows the certificate fingerprint from the release
notes, confirms that `latest.json` names the versioned archive
and `darwin-aarch64`, and confirms that the `release.json` commit SHA is the
tagged, reviewed commit before invitations are sent. New users install this
first updater-enabled version from the DMG; updater installation begins only
with a later, higher signed version.

## Design-partner rollout

Invite five to eight internal partners who regularly operate coding agents and
can use a disposable Linux x86_64 host. Send:

> Tariboy is one desktop workspace for coding-agent sessions across hosts.
> This alpha starts with familiar interactive terminals, then adds reusable
> images, bounded Autopilot, usage, and audit. We are looking for a ten-minute
> observed onboarding and one weekly 20-minute interview. The app has no
> built-in product analytics; optional OTLP is off unless you configure it.
> Please report issues directly and do not use production secrets or
> irreplaceable hosts during the alpha.

Use the [demo script](internal-alpha-demo-script.md) for kickoff and the
[feedback template](internal-alpha-feedback-template.md) after each session.

## Incident and rollback

1. Release owner marks the affected GitHub Release unavailable and records the
   reason on the release issue.
2. Ask affected users to disable Autopilot; use Kill only for unsafe active work.
3. Preserve non-sensitive logs and export support bundles with user review.
4. Preserve data separately. Rollback restores binaries and links only.
   Reinstall the previous verified DMG only with a compatible installation.
   Never point an older daemon at this version's data.
5. Update hosts so their remote daemon matches the rolled-back app.
6. Record affected version, commit, scope, and recovery in the repository issue.

Removing a host does not stop its remote daemon. If a remote daemon must stop,
run `tariboy daemon stop` on that host explicitly.

## Uninstall

Follow the ownership checks in the support guide before removing
`/Applications/Tariboy.app` or the managed `~/.local/bin/tariboy` link.
Stop daemons separately. Preserve `~/.tariboy` unless durable agent data is
intentionally being deleted.
