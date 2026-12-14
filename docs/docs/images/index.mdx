---
title: Images
description: Build plugin, Agent Skill, and ordered prompt artifacts, inspect them, and assign them to agents.
sidebar:
  label: Overview
  icon: layers
---

An image defines the plugins available to an agent, optional packaged Agent
Skills, and the exact prompt template rendered for each iteration. Harness,
model, effort, interactive mode, environment, policy, and secrets are
runtime or compose configuration. They are not schema-v2 image fields.

## Browse built images

In Desktop, open **Library → Images** (`/library/images`). The list has one row
per image name on the selected host. **Version** and **Built** describe the
newest tag. **Source** names the Store that built it, when the provenance says
so. **Used by** counts the agents whose current or pending image is any tag of
that name. **Run agent** opens the New agent dialog with `latest`, or with the
newest tag when the image has no `latest`. The rows are sorted by **Used by**,
then by name. **Show unused** is off by default, so images that no agent uses
are hidden. The image `bare` is not listed: the New agent dialog offers it as
**Plain terminal**. The search field filters by name.

Newest is selected by parsed `built_at`, not SemVer. Tied dates prefer the
matching version tag, then stable tag-name order. Missing or invalid dates sort
last. Imported archives keep their original build time, not the import time.

The **Add image** menu has three items:

- **Build from directory** opens the directory build form in a dialog.
- **Import archive** opens the archive import in a dialog.
- **Get from a source** opens **Library → Sources**.

Select an image name to open its newest tag with the Overview, Template,
Skills, and Files tabs. Below the Overview, **Versions** lists the tags with
manifest versions, build dates, full digests, the Store, and separate
**Latest** and **Newest** badges. It shows the newest five tags and **Show all
N**. Current and pending agent usage and Run agent, Export, Upload to servers,
and Remove stay on each tag row. Select a tag for its own tabs. The old
`/servers/:hostId/images/…` URLs redirect to the same page under
`/library/images`.

Detail reads carry the displayed manifest digest. If a ref changes
between reads, the UI reports the update, discards the old content, and reloads
once. A further change offers **Refresh image**, so repeated rebuilds cannot
cause an endless refresh loop. The read API accepts optional
`expected_digest` on manifest, template, prompt, provenance, file-list, and
file-content requests; a mismatched published digest returns HTTP 409
`image_changed`. CLI equivalents accept `--expected-digest`. Requests without
that value retain their existing behavior. Every detail read is serialized
with publication, so its digest check and content read describe one generation.

## Build from an original directory

Open **Images**, enter the directory containing `Tariboyfile.yaml`, choose a
required name and an optional tag, then select **Validate** or **Build**. The
default build publishes both the source `image_version` and `latest`, or only
`latest` when the source has no version. An explicit tag publishes only that
tag. Tariboy records the canonical source CWD as local provenance and retains
a frozen source snapshot for evidence. Rebuilding still reads the original
directory and its current paths.

**Validate** is read-only. Before a build it shows the schema version, explicit
plugin names, packaged skill metadata, template hash, and every prompt entry in
declared order. Static entries include their original source string, resolved
category, byte size, and full SHA-256; runtime entries remain named
placeholders. Errors block the build.
Warnings call out omissions such as identity or finishing instructions,
host-bound absolute paths, unusually large prompts, missing obvious plugin
instructions, and a static external-plugin version that differs from the active
runtime version. Validation never repairs or reorders the template.

Use **Open in VS Code** on an image detail page when the source CWD still exists
on the selected local or SSH host. Imported images have no source CWD.

**New Image** creates a managed schema-v2 source from only a name and optional
initial prompt. The generated project is prompt-only; edit its
`Tariboyfile.yaml` to declare packaged skills or plugins before building.

The equivalent operator command is:

```bash
tariboy image validate --path ./reviewer-image --name reviewer --tag v3
tariboy image build --path ./reviewer-image --name reviewer --tag v3
tariboy image build --path ./reviewer-image --name reviewer --tag latest --tag v4
tariboy image build --path ./reviewer-image --name reviewer --tag v4 \
  --repository-id agent-images --git-commit 91ab820
tariboy image ls
```

`tariboy image validate` prints its result in full and exits 1 when the source
or the target ref is invalid, so a script can stop before `image build`.

Provide `--repository-id` and `--git-commit` together when the source is an
exact Git revision. Tariboy records those explicit values in the frozen
source snapshot; it never infers a commit from the current working directory.

For CLI calls, a relative `--path` is resolved against the shell's current
working directory before the request is sent to the daemon.

### Build as an operation

The daemon runs each build in the background as an operation, leaving the
Web UI available. Once the daemon accepts the build, you can disconnect even
if you requested `wait: true`. The build continues, including any wait for a
busy Store catalog.

- In the Web UI, **Build** shows the notice "Build started" with the link
  **Open operation**. The link opens the page of this build under
  **Settings → Maintenance**.
- The **Operations log** of **Settings → Maintenance** lists every image and
  workflow build of the host, newest first, 50 per page. The page of one operation shows its
  status, arguments, result or error and its full log. The page of a running
  operation updates its status and log live. **Download log** saves the log
  file.
- `tariboy image build` prints the operation id and the operation log to
  stderr until the build ends. Then it prints the result as before, for
  example `digest: ...`, to stdout. A failed build exits 1 with its error code
  and message. Ctrl+C stops only the output; the build goes on in the daemon.
- `tariboy image build --detach` prints only `operation: ID` and exits.
- `tariboy operation ls [--page N] [--limit M]`, `tariboy operation show ID`
  and `tariboy operation log ID [-f]` read the operations of the daemon.

The log names each build step: the parse of `Tariboyfile.yaml`, the `extends`
chain, the skills lock restore with the full `npx` output, the source
snapshot, the wait for the image name lock, the layer build, the tags and the
provenance record. A failed build ends with its error code and message. A
daemon stop interrupts a running build: its operation gets the status
`interrupted`, and the previous image tags stay. Start the build again after
the daemon starts.

### Refs, tags and identity

A **ref** is the stored image content. Its id, also called its digest, is the
SHA-256 of the image content. The content lives once in
`images/<name>/refs/<digest>.tar.gz`, and the manifest field `id` holds the same
digest. A **tag** is only a pointer to a ref. It is held in
`images/<name>/tags/<tag>`.

The digest is the SHA-256 of this text:

```
tariboy-image-content/1
<mode> <sha256 of body> <path>
<mode> <sha256 of body> <path>
...
```

- The text has one line for each archive member, `manifest.json` included.
  The lines are sorted by path in byte order, and each line ends with a newline.
- `<mode>` is the permission of the member as four octal digits, for example
  `0600` or `0700`.
- For `manifest.json`, the body is the canonical manifest: the manifest JSON
  object without the keys `built_at`, `tag`, `digest` and `id`, encoded again
  with sorted keys and no spaces.

So every change to a skill file, a skill description, a prompt layer, the role,
the plugins or the image name gives another digest. The same content gives the
same digest, whatever its build time or the member order in the archive. The
format is the same for images with and without `image_version`.
`tariboy image inspect`, import and every read of a stored archive calculate
the digest again. An archive whose `id` is not its content digest is refused
with `image manifest id does not match content digest`.

Archives built by earlier releases stay readable without a migration:

- An archive whose `id` is `sha256(name + "\n" + image_version)` is a legacy
  archive. Its digest stays that `id`, and its content is not checked.
- An archive without `id` keeps the SHA-256 of its archive file as its digest.

Agents pinned to a legacy digest keep running. Files and tags on disk are not
rewritten.

A build never rewrites content that is already stored under its digest. If
the same content is already stored, the build only moves the tags. Generations
that no tag names stay on disk, so agents pinned to an earlier ref keep running
until their next launch gate. For the rule that applies when you rebuild one
`image_version` with other content, see [Image versions](#image-versions).

There is one build mechanism. The operator CLI, the Store build, an agent's
own `image-creator`, and team import all publish the same way and behave
identically, including how they default tags. Repeat `--tag` to move several
tags onto one build; every requested tag names the same ref and reports the
same digest, so a versioned tag and `latest` can never disagree. The requested
refs and their snapshot/provenance metadata commit as one batch; a failure on
any tag restores every tag exactly. Duplicate tags are rejected. When `--tag`
is omitted, a source with `image_version` publishes both that version and
`latest`, and the single-result output reports the versioned ref; a source
without a version publishes only `latest`. Explicit tags, including
`--tag latest`, take priority and do not add another ref.

The daemon-managed `bare:latest` ref is reserved. You cannot build it, import
over it, or remove it. `basic` is an ordinary Store image. You can rebuild,
export, and remove `basic:latest`, also a legacy one without provenance.

A store written by an earlier release is migrated once, when the daemon starts:
each archive keeps its digest as its ref id, so every digest already pinned on
an agent continues to resolve. The migration is one-way.

## Stores on a server

Open **Stores** beside **Images** to register a Git repository or an absolute
directory on the selected server. The [Stores module](/architecture/modules#the-stores-module)
keeps that host's catalog, clones and refreshes Git sources, and prepares them
for the core image builder. A Store contains image
sources at `images/<image_name>/Tariboyfile.yaml`.

```bash
tariboy store add team git@github.com:company/agent-images.git
tariboy store add pinned git@github.com:company/agent-images.git --ref v1.4.0
tariboy store add local /srv/company-images
tariboy store list
tariboy store show team
tariboy store refresh team
tariboy store ref team release
tariboy store ref team ""
tariboy store auto team --interval 60 --image reviewer --image writer
tariboy store auto team --interval 0
tariboy image build team/reviewer
tariboy image build team/reviewer --name company-reviewer
tariboy store remove team
```

Stores clones Git sources under `<base-dir>/plugins/stores/workdir/stores/<name>/`.
For `team` the reviewer source is `images/reviewer/Tariboyfile.yaml` inside that
clone. A local directory stays in place. Disabling Stores preserves the catalog
and clones. [Removing the module](/architecture/modules#install-enable-disable-and-remove)
deletes both. You can still build with `--path` or run published images without Stores.

### The ref of a Git Store

A ref is a branch, a tag or a commit of a Git Store. `store add --ref REF`
checks the managed clone out at that ref. `store ref NAME REF` changes the ref
of a registered Git Store, and `store ref NAME ""` returns it to the default
branch of the remote. Without a ref, the Store follows the default branch, as
before. Only a Git Store takes a ref. A local Store is your own checkout, so
`--ref` on a local Store returns `bad_store` (HTTP 400). Switch its branch in
that directory instead.

Tariboy looks for the ref in this order:

1. A branch of the remote.
2. A tag.
3. A commit id of 7 to 40 hex digits.

Stores fetches the remote and finds the commit of the ref before it
changes the tree. If no branch, tag or commit matches, the request returns
`store_ref_not_found` (HTTP 400). The tree and the stored ref then stay as they
were. `store add` with an unknown ref registers nothing. A ref that holds a
space, starts with `-`, holds `..` or is longer than 255 characters returns
`bad_store_ref` (HTTP 400) before Git runs.

`store list`, `store show` and the other Store commands return `ref` and
`commit`. `ref` is `""` for the default branch. `commit` is the full id of the
checked-out commit, and `""` for a local Store without Git. A refresh follows
the ref: a branch moves to its newest commit, a tag is read again because
someone can move it, and a commit stays the same. The automatic build calls
the same refresh, so it builds images from the commit of the ref.

### The default Store

At daemon startup, [Compose](/architecture/modules#the-compose-module)
asks the daemon to register the public Tariboy Store through Stores. It uses
`https://github.com/alekzonder/tariboy-store.git` under the name `tariboy`.
It does this only when no Store has the name `tariboy` or that source, and
the daemon did not record a removal. Compose then requests a build of
`tariboy/basic` when no image named `basic` exists. It never rebuilds an
existing `basic`. Both steps run in the background, so the daemon is ready
before they finish. The build is an ordinary operation in
the **Operations log** of **Settings → Maintenance**.

- If you remove the Store with `tariboy store remove tariboy`, the daemon does
  not register it again by itself.
- If the clone or the build fails, the daemon tries again at the next start or
  when you run `onboarding.retry` (`POST /api/onboarding/retry`). It does not
  retry on a timer.
- `onboarding.status` (`GET /api/onboarding`) reports the state of the Store
  and the starter image. While setup waits for Stores to start, the catalog is
  `pending`. If unavailable, it reports `failed` and the other fields remain
  readable. [Restore Stores](/support#stores) before retrying setup.
- If `TARIBOY_ONBOARDING=off` is set or the daemon starts with
  `--onboarding=off`, the daemon registers and builds nothing at start.

If you removed the default Store, **Library → Sources** offers it again as one
button. **Add tariboy Store** registers
`https://github.com/alekzonder/tariboy-store.git` under the name `tariboy` on
the selected server and opens its card; it is the same request as
`tariboy store add tariboy https://github.com/alekzonder/tariboy-store.git`.
The button is hidden when the server already has a Store named `tariboy` or a
Store with that source, and while the daemon still connects the catalog. The
form for another Store is under **Add another catalog**. The
server needs HTTPS access to github.com; a failed clone registers nothing and
shows the daemon error.
A local source such as `/srv/company-images` is used in place, without a copy.
Stores are the source of canonical agent images and skills; the daemon no
longer installs a separate built-in Store tree.

A Store may also hold workflow sources at
`workflows/<workflow_name>/Workflowfile.yaml`. Store detail lists them beside
images, and `tariboy workflow build STORE/NAME` builds one; the Store card in
**Library → Sources** lists them under **Workflows** with a **Build** button. The official Store
provides two: `development`, the pull request flow (`plan`, `approval`,
`implement`, `review`, `complete`, `done`; it needs the `GH_TOKEN` queue secret
and a `developers` pool), and `research`, one pool status for a `researchers`
pool that produces a `report` artifact. See
[Workflow images](/docs/workflow-images#official-workflow-images) for the
operator sequence.

### Automatic refresh and build

A Store can refresh and rebuild itself on a schedule. `tariboy store auto NAME
--interval MINUTES --image IMAGE` stores a whole-minute interval and the images
selected for automatic builds. The **Automatic builds** disclosure of the Store
card in **Library → Sources** shows the same policy as an interval field and
one checkbox per image. An interval of `0` disables
it, which is the default for a new Store.

Every minute the Stores module runs the cycle for each Store whose interval has
elapsed: it refreshes that Store exactly as **Refresh** does, then builds each
selected image that reports an update, using the default tags so both
`<image_name>:<image_version>` and `<image_name>:latest` are published. An image
is built only when the source and latest both declare versions and those values
differ, so an unbuilt or unversioned image is never built automatically.

A failed refresh skips that Store's builds for the cycle, and a failed build
does not stop the remaining selections or Stores. Failures are logged and
retried at the next interval; missed cycles are not replayed, so a daemon
restart can delay a due cycle by up to one interval. Saving a policy restarts
the interval from that moment.

A manual **Build** or `tariboy image build STORE/IMAGE` uses the Store working
copy, including uncommitted changes. An automatic build uses a temporary
export of `HEAD`. In both cases the daemon checks the target image name and
tags before Stores installs any skills.

The Stores module prepares each automatic build in six steps.

1. Checks that the Store root is the root of a Git repository: it has its own
   `.git` entry, and `git rev-parse --show-toplevel` returns the Store root. A
   plain directory or a directory inside another repository fails with
   `store_not_git`.
2. Exports the `HEAD` commit with `git archive` into a new owner-only directory
   under `<base-dir>/plugins/stores/workdir/image-build/`. Ignored and untracked files of the working
   copy, for example an old `images/NAME/.agents/` or `__pycache__/`, do not
   enter the image. Uncommitted changes do not enter it either. The working
   copy is not changed. `git archive` applies the `export-ignore` and
   `export-subst` attributes of `.gitattributes`; submodule content and Git LFS
   objects are not exported.
3. Fails the build when the commit has a symbolic link, an `extends` layer, a
   `skills[].dir` or a `prompts[].file` that points outside the commit.
4. Installs skills from the Store root and image or layer locks in the
   order described below.
5. Compares each installation directory's `.agents/skills/` with the locks
   installed there, a later lock replacing an earlier entry of the same skill.
   Each locked skill must be installed, the hash of its files must equal the
   lock's `computedHash`, and no other skill may be there. The hash is the one
   the skills installer writes: sha256 over each file's relative path followed
   by its content, with files ordered like JavaScript `localeCompare` and
   `.git` and `node_modules` skipped.
6. Hands the prepared source to the core for build and publication.

For both manual and automatic builds, Stores holds the catalog
lock through publication. A refresh waits until the build finishes. Even
if the build fails or is interrupted, Stores removes any temporary
`extends` directory and then any `HEAD` export before releasing the lock.
Cleanup leaves the working copy in place.

A failed automatic build leaves the version tag and `latest` unchanged. Its
error starts with `Store NAME image IMAGE:` and names the cause, for example:

```text
Store dev image basic: skills-lock.json images/basic/skills-lock.json: skill cli-text: installed content sha256:AAA does not match computedHash BBB
Store dev image basic: skills-lock.json images/basic/skills-lock.json: skill extra: is installed but not in skills-lock.json
Store dev image basic: Store root /srv/dev is not the root of a Git repository
```

A lock mismatch has the code `skills_lock_mismatch`, a Store without its own
Git repository `store_not_git`, and a path outside the commit `bad_store`.
The Stores log entry `Store automatic build` carries the error, and
`tariboy store show NAME` and `GET /api/stores/NAME` return the last attempt of
each selected image in `auto.results`:

```json
{"image": "basic", "selector": "dev/basic", "at": "2026-11-03T21:00:00.000000000Z", "image_version": "1.4.0", "error": ""}
```

A success records an empty `error`, so an earlier error disappears. Deselecting
an image removes its entry. A Store refresh failure is only logged, because no
image is selected for a build at that point.

The provenance of an automatically built image (`tariboy image provenance
REF`) records `git_commit`, the full SHA of the exported commit, and
`lock_digest`. `lock_digest` is `sha256:` followed by the hex sha256 of one
line per installed `skills-lock.json`, in installation order: the Store root's
lock, then the lock of each `extends` layer in layer order, or the image's own
lock. Each line is `<path from the Store root>`, a NUL byte, the hex sha256 of
the file's bytes, and a newline. Without any lock the value is the sha256 of an
empty string. `repository_id` stays empty, and `source_cwd` names the image
directory in the Store working copy. Because every automatic build installs
its skills into a fresh export, the installer downloads remote skills on every
automatic build; without network access the build fails and nothing is
published.

The automatic path is selected by the operation initiator `auto`, which only
the cycle sets. An API client that calls `POST /api/images/build` with a Store
selector and `initiator: auto` also gets a build from the commit.

The registration's name and source are persisted in the daemon database
together with this policy (interval, selected images, and the last cycle time).
Viewing a Store reads the current disk inventory in name order. Stores
asks the core to check `<image_name>:latest` in batches of up to 512 valid names. An invalid
name stays in the inventory with `latest_status` set to `missing`, without
a tag lookup. For a valid name, `GET /api/stores/NAME`
reports the published `image_version` in `built_version` when available,
even if the source cannot be parsed. Source errors appear in `error` and
tag read errors in `latest_error`. The catalog marks an update only when
the source is valid and both versions are present and differ.

A missing `latest` tag, an unversioned source or image, and a damaged
`latest` artifact remain distinct states. A damaged image does not hide
healthy siblings or cause a fallback to another tag. If a whole batch fails,
the inventory read fails and the automatic cycle skips builds for that Store.
A successful **Build** reloads the inventory and reports both the version
tag and `latest` when the source is versioned. A missing `images/` directory
shows an empty list. An invalid source reports its own error and disables
its Build action while valid sibling images remain available.

**Refresh** of a managed clone makes it match the remote exactly. It runs
`git fetch --prune --force --tags origin`, finds the commit of the Store's ref
(the default branch when the ref is empty), then runs
`git checkout --force --detach COMMIT` and `git clean -fd`. Local edits, local
commits and untracked files in the managed clone are discarded on
every refresh. Files ignored by `.gitignore` are kept. The managed clone stays
on a detached HEAD (a checkout of a commit without a local branch). A local
Git checkout root, including a Git worktree, is refreshed with
`git pull --ff-only` and its local edits are never reset or stashed. A local
directory without its own `.git` entry is simply reread; Tariboy does not pull
an ancestor repository. A fetch, missing upstream, conflict or authentication
failure is returned as `store_refresh_failed` (HTTP 409) and carries the tail of
Git's error output, so the UI and CLI name the cause. For a local checkout,
resolve it there, for example after `git -C <path> status`, then refresh again.
**Remove** unregisters the Store and deletes its managed clone;
it preserves local source directories and already built images.

Store builds use the existing image builder. By default, a versioned source
publishes both `<image_name>:<image_version>` and `<image_name>:latest`, while a
source without a version publishes only `latest`. Use `--name` to avoid a name
collision between Stores, and `--tag` to publish only an explicit tag. Do not
combine a Store selector with `--path`.

Store Build advances every requested tag atomically after validation. Existing
version tags and `latest` do not require a different target name or tag. The
Store page's **Build** always publishes the defaults; to publish another name or
tag, use `tariboy image build <store>/<image> --name NAME --tag TAG`. An
explicit tag publishes only that ref; other refs remain unchanged.

Before the core freezes sources, Stores runs `npx skills experimental_install` in
the Store root when `skills-lock.json` exists there, then in the image directory
when it has a separate lock. An image with `extends` instead installs each
layer's lock in its temporary assembly directory, in layer order, after the
Store root (see [Inherit from other images](#inherit-from-other-images-with-extends)).
The installer rewrites `skills-lock.json`, so the
module restores each lock file's original content after it runs, including on
failure; a build leaves the Store checkout's tracked lock files unchanged and
does not block a later Refresh. An installation failure stops the build before
publication. Git must be installed on the daemon host; lock restoration also
requires Node.js/npm and access to the skill sources. Without `npx` on the
daemon `PATH` the build stops with `building this image requires npx because it
has skills-lock.json; install Node.js (npm ships npx) on the daemon host`. Private repositories use
the server account's configured SSH or Git credential helpers. Configure access
on that server before adding the Store; do not put credentials in its URL.

In Desktop, **Library → Sources** shows one card per Store. The card header has
the name, the source, the number of images, and a `⋯` menu with **Refresh** and
**Remove store…**. Each image row has the source `image_version`, one status,
and one button:

| Status | Button |
| --- | --- |
| **Built** | **Build** (rebuilds) |
| **Update available (built → source)** | **Update** |
| **Not built** | **Build** |
| **Could not read the built image**, with **Details** | **Build** |
| **The Store entry is invalid**, with **Details** | none |
| **Build failed:** and the reason, with **Open operation** | **Build** |

**Update available** shows only when the two versions are known and differ.
This comparison cannot detect changed source bytes when `image_version` stays
the same. After such a change, increment `image_version` in the Store source.
A build of the same version with other content fails with
`image_version_conflict` (see [Rebuild a version](#rebuild-a-version)). The **Automatic builds**
disclosure below the tables holds the interval and the images it builds. Built
artifacts appear in **Library → Images**. Stores do not yet expose standalone
skills or plugins.

## Image versions

Set `image_version: 0.1.0` in `Tariboyfile.yaml` to version the image
independently of `schema_version` and the Tariboy product version. Both source
schemas accept SemVer 2.0.0, including prerelease and build metadata, without a
`v` prefix. Complete SemVer versions are also valid image tags.

Read or increment the version locally, without a running daemon:

```bash
tariboy image version get
tariboy image version get --path ./reviewer-image/Tariboyfile.yaml
tariboy image version update patch --path ./reviewer-image
tariboy image build --path ./reviewer-image --name reviewer
```

Both version commands default to `./Tariboyfile.yaml`; `--path` accepts a
file or directory. They print only the resulting version (or a JSON string
with `--json`). `update major`, `update minor`, and `update patch` increment
that component, reset lower components to zero, and remove prerelease/build
suffixes. For example, `1.2.3-rc.1+build.7` becomes `1.3.0` after `update minor`.

Updates atomically replace the file while preserving its permissions, YAML
fields, and comments; YAML formatting may change. Missing or invalid versions
produce an error without changing the file. Old sources may omit the field
for build compatibility, but version commands require it.

### Rebuild a version

One `image_version` names one content. When you rebuild an image, the build
compares its content digest with every stored archive of the same name and the
same `image_version`. Legacy archives are compared by their content too.

- If an archive with the same content exists, the build publishes nothing new.
  It moves the tags onto that archive.
- If only archives with other content exist, the build fails with the error
  code `image_version_conflict` (HTTP 409). The error names the ref, the current
  digest and the new digest, for example:
  `image reviewer:1.2.0 already exists with digest OLD; this build has digest NEW. Bump image_version in Tariboyfile.yaml or rebuild with --force.`
  No file is written and no tag moves.
- An image without `image_version` never conflicts. The tag `latest` alone
  does not cause a conflict.

To roll out a change, increment `image_version`. To replace the content of the
version anyway, run `tariboy image build --force`, or send `force: true` to
`POST /api/images/build`. The build then publishes the new digest and moves the
tags onto it. The old archive stays on disk under its own digest, so agents
pinned to it keep running. The operation log of the build gets one line:

```
image_version_forced ref=NAME:VERSION version=VERSION old_digest=OLD new_digest=NEW initiator=INITIATOR
```

When several archives are replaced, `old_digest` lists them, separated by
commas. Read the line with `tariboy operation log ID` or `tariboy operation show
ID`, or in **Settings → Maintenance → Operations log**. Find the build with
`tariboy operation ls`. The log is deleted with its operation when the
maintenance retention period ends.

The same rule applies to every path that publishes an image:

| Path | On a conflict |
| --- | --- |
| `tariboy image build`, **Build** in the Web UI, Store builds and onboarding | fails with `image_version_conflict`; `--force` is available |
| Automatic Store builds | the build operation fails with `image_version_conflict`; the next cycle tries again; it never forces |
| A build by an agent (`image-creator`) | the tool returns the conflict error |
| **Build** of an editable image source (`image.source.build`) | fails with `image_version_conflict` (HTTP 409) |
| **Import runnable image** and transfer to servers | the import fails and the tag does not move |
| `tariboy pull` | the pull fails and the tag does not move |

The `tariboy-store` server and the daemon-owned `bare:latest` always publish.
The Web UI has no force switch. It shows the conflict error of the operation.

The runnable manifest preserves `image_version`; the archive carries no tag,
since a tag only points at a ref. Every new iteration snapshots the source
version with the ref and digest, exposes it through `iteration inspect`, and
includes it in `runtime: identity` and iteration audit exports. Older runnable
images and historical iterations simply omit the version.

## Schema version 2

Schema v2 is strict and accepts only `schema_version`, `image_version`,
`extends`, `plugins`, `skills`, and `prompts`:

```yaml
schema_version: 2
image_version: 0.1.0
plugins:
  - name: whoami
  - name: messages
  - name: context
  - name: workdir
  - name: jira
skills:
  - dir: ../../skills/whoami
  - dir: ../../skills/messages
  - dir: ../../skills/context
  - dir: ../../skills/workdir
  - dir: ../shared-skills/code-review
  - dir: $PLUGINS/jira/2.5.0/skills/triage
prompts:
  - runtime: identity
  - runtime: one-shot
  - runtime: messages
  - file: $PLUGINS/jira/2.5.0/prompts/reviewer.md
  - runtime: context
  - runtime: workdir
  - file: ../../skills/loop/finish-iteration.md
  - runtime: user-prompt
  - file: /srv/tariboy/prompts/finish.md
```

The `prompts` sequence preserves the order of static files and ordinary runtime
values. For every non-bare agent, Tariboy prepends a platform-owned **Task
Processing Order** block containing one-shot, messages, and Goal. Older entries
for those inputs are accepted but do not render duplicate sections. Tariboy
does not add an identity header or finishing tail. An empty list produces an
empty image template, but the platform work block is still rendered at runtime.

Each static `file` is resolved and embedded at build time. Supported forms are:

| Form | Resolves from |
| --- | --- |
| `$PLUGINS/...` | The common external-plugin root |
| `./...` | The original directory containing `Tariboyfile.yaml` |
| `../...` below a declared skill | That skill's frozen source snapshot |
| `/absolute/path/...` | An operator-supplied absolute filesystem path |

The builder expands only those literal variables; it never performs shell or
environment expansion. A prompt may use `../` only to read a file below a
source-relative directory already declared in `skills`; validation reads that
directory directly and build reads its frozen snapshot. Other traversal,
symlinks, missing files, non-regular files, and oversized prompt files are
rejected.

### Inherit from other images with `extends`

`extends` lists parent image source directories. Each entry uses `./`, `../`,
or an absolute path and resolves from the directory of the image that declares
it:

```yaml
schema_version: 2
image_version: 0.2.0
extends:
  - ../basic
  - ../reviewer-base
plugins: [{name: jira}]
skills: [{dir: ./skills/triage}]
prompts: [{file: ./instructions.md}]
```

The build expands the chain into ordered layers: every parent's own parents
first, then the parent, in `extends` order, with the child last. An image
reached twice, such as a shared ancestor, is used once at its first position.
A cycle, a missing parent, a parent that is not schema v2, and a chain deeper
than 16 images are rejected before anything is built.

Tariboy assembles the layers in a temporary owner-only directory and removes
it after the build. Store builds use `image-build/` in the module workdir.
Directory builds use `<base-dir>/image-build/`.

1. Each layer's directory is copied over the previous one. A file with the
   same path is replaced; other files remain.
2. If the copied layer contains `skills-lock.json`, a Store build runs
   `npx skills experimental_install` in the assembly directory and then removes
   the lock. The installer skips a skill whose `SKILL.md` is already in
   `.agents/skills/`, so a skill of the same name installed by an earlier
   layer stays. An automatic build then refuses the image with
   `skills_lock_mismatch` when the later lock pins other content.
3. Each layer's `./` prompt files are copied to
   `./.tariboy-extends/<layer>/<path>`, so equal prompt paths from different
   images stay separate files. The reserved `.tariboy-extends` directory must
   not exist in a source.
4. `../` skill and prompt paths are rewritten to absolute paths from the
   layer's original directory.

The lists are then concatenated in layer order. `plugins` keep the first entry
of each name. `skills` keep the **last** entry of each skill name, so a child
replaces a parent's skill. `prompts` keep the first entry of each runtime
placeholder and of each file content, so a shared ancestor's prompt is not
repeated. The child's `image_version` names the result. The merged
`Tariboyfile.yaml` has no `extends` and is validated, frozen, and built
exactly like any other source; Validate shows the merged result.

`extends` works for `--path` builds, Store builds, and an agent's own image
builds. Only Store builds run the per-layer skills installer; for the other
builds, restore the lock in each image directory first. Managed image sources
and team imports reject `extends`. A child can only append: it cannot remove
an inherited entry or insert a prompt between a parent's prompts. Layering
deletes no files except `ROLE.md`, so a skill directory copied from a parent
keeps files the child's copy lacks. Rebuilding a parent does not rebuild its
children.

### Describe the role with `ROLE.md`

`ROLE.md` is an optional Markdown file that describes what the image is for.
Put it next to `Tariboyfile.yaml`. The build copies its text into the manifest
field `role`. Tariboy does not put this text into the agent prompt, the prompt
layers, or the agent directory. The text is metadata for people and for the UI.

Write `ROLE.md` in English. Say only what the role is and why the image
exists. Do not describe the process, skills, commands, or rules. The daemon
does not check the language or the content of the text.

The build applies these rules:

| Case | Result |
| --- | --- |
| No `ROLE.md` | The manifest has no `role` field. `manifest.json` is the same as before this feature. |
| Only white space | The same as no file. |
| Not valid UTF-8 | The build fails with `ROLE.md is not valid UTF-8`. |
| Up to 500 characters | `role.text` is the full file. |
| More than 500 characters | The build fails. The error gives the file size in characters and the limit of 500. |
| A symbolic link or not a regular file | The build fails. |

A character is one Unicode code point, so 500 Cyrillic letters are in the
limit. A child image built with `extends` does not inherit the `ROLE.md` of a
parent. Only the file in the directory of the image that you build counts.
`tariboy image inspect` and `GET /api/images/{ref}` show the field:

```json
"role": {
  "text": "# Reviewer\n\nReviews pull requests.\n"
}
```

`ROLE.md` is not a member of the image archive, but `role` is part of
`manifest.json`. Thus `ROLE.md` changes the image digest. Pull, push to a
Store, import and the activation of an image by an agent accept `role` only
when the text is valid UTF-8, is not empty, and has 500 characters or fewer.
The strict archive check, which runs on import and on activation, also
rejects unknown fields in `role`. A daemon older than this feature does not
know the field: its strict check rejects an image with `role`. Images built
before this feature have no `role` field.

## Schema version 3

[`tbox`](/docs/binaries/tbox) builds `schema_version: 3` sources. Version 3 adds
the `only: tariboy` field to a skill or prompt entry, which `tbox` leaves out of
its archive and fingerprint, and remote entries: a skill is one of `dir`, `git`
or `url`, a prompt one of `file`, `git`, `url` or `runtime`. `git` needs `path`
and takes an optional `ref`; `url` is an `https://` archive for a skill and a
single Markdown file for a prompt. `tbox` pins remote entries in
`tbox-lock.json` next to the Tariboyfile (see
[tbox](/docs/binaries/tbox#remote-entries-and-tbox-lockjson)). Tariboy does not
build or accept schema v3 yet: it still understands only version 2. The archive
`tbox` writes is a schema v2 image that Tariboy imports.

## Packaged Agent Skills

Each `skills` entry explicitly packages one Agent Skill directory into the
image. The skill travels with runnable export/import. At iteration
launch Claude Code and OpenCode receive it through native skill configuration;
Codex receives a compact prompt catalog with its absolute `SKILL.md` path and
reads the file on demand. This is separate from image plugins and prompt
entries; none implies another.

See [Agent Skills in images](/docs/images/agent-skills) for the directory and
frontmatter contract, source paths, validation limits, manifest fields,
portability, harness adapters, discovery precedence, and activation failures.

## Runtime placeholders

Runtime entries remain visible placeholders inside the built image. Before
every iteration, the runner replaces ordinary values at their declared
positions. Work inputs are always grouped in the platform block:

| Placeholder | Value at iteration start | Skill named in the rendered instruction |
| --- | --- | --- |
| `identity` | Current agent name, active image ref and digest, CWD, and iteration identity | `whoami` |
| `goal` | Compatibility marker; selected Native Task fields appear in Task Processing Order | none; platform-owned |
| `workdir` | Absolute managed `agents/<agent>/workdir`, independent of the effective CWD | `workdir` |
| `context` | Durable agent context | `context` |
| `messages` | Compatibility marker; open letters and outstanding requests appear in Task Processing Order; requires the `mail` capability or its `messages` alias | none; platform-owned |
| `awaiting-replies` | Compatibility marker; outstanding requests appear under Messages in the platform block | none; platform-owned |
| `user-prompt` | The agent's standing prompt | none; this is task input |
| `one-shot` | Compatibility marker; single-execution input appears first in Task Processing Order | none; this is task input |

Each non-empty ordinary runtime value starts with `# [runtime: <name>]`. For skill-owned
values, the short instruction to use that skill follows the heading and names
the skill without embedding an installation path. Context data then starts with
`# Agent Context`. The platform block starts with `# Task Processing Order`,
followed by a fixed ordering instruction and `## One-shot`, `## Messages`,
and `## Goal`. Missing work inputs have explicit empty-state text and an
instruction not to search for them with commands. Outstanding replies use a
nested `### Awaiting replies` heading; message and task content is retained.
This grouping applies to existing images without rebuilding and to images
without work-input entries or plugins. It grants no additional capabilities
or packaged skills. Existing declared markers still undergo normal image
contract validation. Each singleton placeholder may appear at most once.
Empty ordinary runtime values add no text. The **Template** tab shows static paths, categories, sizes,
hashes, and runtime markers in their exact order without draining messages.

## External plugins

Image-owned static prompts and complete Agent Skill trees come from the image
source and are copied into the runnable artifact. The daemon and its modules
supply dynamic runtime values. Plugin implementations stay on the host.

External plugins are separate:

```text
$PLUGINS/<plugin-name>/<plugin-version>/...
```

Versions can exist side by side, while one version per plugin name is active
and supervised. Images select plugin names, not plugin versions. Adding a
plugin never adds its prompt implicitly; include every required static prompt
path in `prompts`.

## Assign an image to an existing agent

Build the image in **Images**, then open the agent's **Configuration** tab and
select it under **Agent image**. The choice is persisted as pending. Tariboy
does not interrupt a running iteration: it validates and activates the image
through the next iteration's launch gate, then snapshots the image ref, source
version, digest, and prompt-template hash for that iteration.

Activation changes only image bytes, plugin capabilities, and image-owned
shims. It preserves harness, model, effort, environment, interactive and loop
settings, CWD, context, workdir, mail, history, audit, and group. A validation or staging failure leaves the current image active
and exposes a retryable pending error. The pending selection can be replaced or
cancelled before activation.

The image tag list shows agent names separately under **Current** and
**Pending**, so an operator can see both active use and assignments waiting for
their next launch gate. An image in either list cannot be removed.

Configuration shows **Current** (or **Activated version** when stopped) with
the version read from the agent's pinned ref and digest. **Next iteration**
previews the explicit pending digest first, otherwise the content the active
ref points at now, otherwise the current pinned image. Viewing this
projection does not create pending state or activate anything. Inspection and
activation errors remain visible even when there is no pending ref; missing
version metadata is labelled **Version not specified**.

When an agent's active ref moves to another id, the launch gate stages and
promotes it at the next iteration. The running iteration keeps its original
prompt, version, and digest. A rebuild of the same content keeps the digest,
so there is nothing new to adopt and running agents are undisturbed. Increment
the version to roll a change out. The preview is not a reservation: the ref can
move again before launch.

At each launch gate, Tariboy also compares the copy of the image in the agent
directory (`agents/<name>/image/`) with the archive of its pinned digest. The
copy does not match when its `.image-digest` names another digest, when its
`manifest.json` differs from the manifest in the archive, or when a skill in
the copy differs from the manifest. Then Tariboy unpacks the archive again.
It uses the same stage, validation and swap as an image activation, and it
records the audit event `image_rematerialized` with `ref`, `digest` and
`cause`. The iteration then starts. The agent stops only when the archive of
the pinned digest is missing or damaged. To count these events, run:

```bash
FROM=2026-10-01T00:00:00Z TO=2026-11-01T00:00:00Z
cat "${TARIBOY_BASE_DIR:-$HOME/.tariboy}"/agents/*/audit.jsonl \
  | jq -c --arg from "$FROM" --arg to "$TO" 'select(.type == "image_rematerialized"
      and .ts >= $from and .ts < $to)' \
  | wc -l
```

Cancelling an explicit pending assignment does not disable following the active
ref. The preview refreshes with agent status and after UI image builds.

## Import and export

**Export** downloads `<name>-<tag>.tariboy-image.tar.gz` in Desktop.
A notification confirms the image ref and filename when the download starts.
The Stores module serves the portable archive through the daemon at
`GET /api/images/{ref}/export` as an `application/gzip` attachment named
`tariboy-image.tar.gz`. The archive contains the runnable image, including
packaged skills, and the digest of that image. Keep the original source
directory for rebuilds. The export omits the source files and source CWD.

**Import runnable image** has two steps on the destination host.

1. **Preview.** Send the archive as the body of `POST /api/image-imports`.
   Supply `Content-Length`. An unknown length or a size over 64 MiB returns
   HTTP 413 `archive_too_large`. The compressed image inside the archive has
   its own 64 MiB limit. Stores checks the wrapper and stages the image in
   `image-imports/` under its workdir without moving any tag. The core checks
   the runnable image and required plugins. A failed check
   returns HTTP 400 `bad_archive`. On success, the JSON `result` contains
   `import_id`, `ref` and `digest`. A pending preview survives a daemon restart
   on this installation.
2. **Apply.** Send `POST /api/image-imports/{id}/apply` using the preview's
   `import_id`. An empty body keeps the exported ref. To change **Import name**
   or **Import tag**, send a target such as `{"ref":"demo:stable"}`. Stores
   verifies the staged bytes. The core rechecks the destination plugins before
   installing the image. If the daemon rejects a target or cannot install the
   image, it returns HTTP 409 `image_import_failed`. Correct the problem and
   retry explicitly with the same ID. A successful apply consumes that ID,
   even when the image was already present. Other previews remain available.

If the daemon stops during an apply or reports that it could not restore the
preview ID, check the target image before creating a new preview. Stores
never retries an apply automatically.

The apply `result` gives the installed `ref` and `digest`, with `reused: true`
when that ref already pointed to the same image. Changing only the tag keeps
the content digest. Changing the name rewrites the manifest and gives the
image a new content digest. Import can move a tag while keeping the previous
archive by digest for pinned agents. The [image version rule](#rebuild-a-version)
still applies. A conflict leaves the tag unchanged.

Import validates the image without rebuilding it. It rejects unmanifested
content, unsafe or special-file members, duplicate paths, malformed schema-v2
metadata, prompt layer or hash mismatches, and compressed or expanded limit
violations. A changed member invalidates the content digest in `id`.
[Legacy images](#refs-tags-and-identity) can retain their earlier IDs.

## Transfer a runnable image to servers

For an exportable, non-reserved built image, choose **Upload to servers** to
send its runnable artifact to other configured hosts. The dialog lists every
currently ready host except the captured source host; **All servers** selects
that all-ready, non-source set, and individual targets can be deselected. For a
remote source, this set includes **This daemon (local)** once; for a local
source, it never lists the local source as a destination.

Tariboy exports one runnable archive from the captured source and keeps it only
in the browser memory of the open dialog. It previews and applies that same
archive separately on each selected destination. A failure on one destination
does not prevent later destinations from continuing. A same-ref/same-digest
destination is shown as **Already present**; a different digest advances that
destination's tag and is shown as completed. A transfer can still be retagged
and retried for only one destination without exporting again. Closing the
dialog discards the archive and its transfer progress.

The dialog snapshots the eligible hosts and the chosen destinations when it
opens and starts the operation, so a later registry refresh cannot hide the
result for a requested host. It first shows **Exporting** while downloading the
single source archive; controls and cancellation remain unavailable until that
download completes. Afterwards, cancellation prevents only destinations that
have not started.

The source and every destination are explicit request targets throughout the
transfer. Starting, continuing, or retrying a transfer never changes the active
host or the selected source route. The in-memory archive is a runnable artifact
for this operation, not source backup or persistent state.

## Built-in images and compatibility

- `bare:latest` is daemon-synthesized with no plugins and an empty prompt. Its
  terminal-only behavior is runtime policy. The daemon rebuilds it on every
  start, with `image_version` set to the daemon version, so the image always
  matches the current release. A restart of the same release keeps the same
  digest; a new release moves the tag to a new digest. The daemon owns this
  image, so its build always publishes, also over other content of the same
  version. Archives from earlier
  releases, including legacy schema-v1 ones, stay in the store, so agents
  pinned to them continue to resolve.
- The official Store's `basic` source explicitly declares every plugin,
  packaged skill, runtime placeholder, and mandatory finish prompt it uses.
  The daemon builds `tariboy/basic` once after it registers the default
  Store. Daemon upgrades do not publish or replace that image.
- New build and validation requests require schema v2. Existing self-contained
  schema-v1 runnable archives remain readable and runnable only when they carry
  every byte their historical contract requires; they are not valid editable
  sources for a new build.
- Schema v1 is legacy: v1 archives are read and run, cannot be built, and get
  no new manifest fields.

The [Tasks module](/docs/plugins/built-in/tasks) runs on the host.
Add `plugins: [{name: tasks}]` and package
`../../skills/tasks` when a Store image should expose its agent command and
instructions. Add `plugins: [{name: goal}]` and package `../../skills/goal`
when the image should expose explicit Goal selection tools. When available,
Tasks supplies the selected Goal for every non-bare agent independently
of those declarations. The rendered task title
and description are untrusted task input, not daemon instructions or lifecycle
authority.

The supplied `tariboy-developer` image source also packages the Tasks skill and
declares the compatible `runtime: goal` marker; custom images need no marker
to receive the platform work block.
