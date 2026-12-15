---
title: image-creator
description: Build a runnable Tariboy image from any source directory readable by the daemon.
sidebar:
  label: image-creator
  icon: package-plus
---

`image-creator` allows an agent to publish an image to the current host's image
store, through the same build mechanism the operator CLI uses. It is optional and is not included in the official Store's
`basic` source.

The [Stores module](/architecture/modules#image-archives-and-agent-builds)
serves `POST /tools/image/build`. The gateway identifies the agent and the
core checks its capability before publishing. The call is synchronous and
leaves no entry in the Operations log. An authorized call without a running provider
returns `503 module_unavailable`.

## Capability surface

Create a directory containing `Tariboyfile.yaml`, then build it:

```bash
scripts/image_creator.sh build \
  --name reviewer \
  --tag v1 \
  --path ./reviewer-image
```

`--name` and `--path` are required. Omitting `--tag` publishes the source's
`image_version` and `latest`, exactly as the operator CLI does, or only
`latest` when the source declares no version. A successful response identifies
the name, the published tags, the ref digest, and the layer count. The image is
stored on the same host and can be assigned to an agent through the normal
image workflow.

A tag that already exists, `latest` included, is moved onto the new build
rather than refused. Reserved refs (`bare:latest`, `basic:latest`) stay
rejected.

## Source paths

The daemon resolves a relative `--path` against the managed
`agents/<agent>/workdir`, independently of the configured CWD. An absolute path
may select any directory readable by the daemon process. A relative path may
also contain `..` or pass through a symlink to select such a directory.

Skill and prompt paths use the ordinary image builder rules, including explicit
absolute paths and source-relative declared skills. Grant `image-creator` only
to agents trusted to read and package image sources available to the daemon
account.

## Manifest and plugin validation

New sources must use schema v2 and preserve an explicit plugin list plus ordered
prompt/runtime template. Schema-v1 source builds fail with migration guidance.
Built-in names are validated against Tariboy's registry; external names must
resolve to installed plugin metadata on the same daemon.

The build writes to the daemon's shared image store through the one publication
mechanism. It does not assign the image to the creating agent or change a
running iteration; an agent adopts a moved ref at its next launch gate.

## Prompt integration

```yaml Tariboyfile.yaml
plugins:
  - name: image-creator
skills:
  - dir: ../../skills/image-creator
```

The packaged image skill teaches the authoring command. The capability is the
authorization to build from directories readable by the daemon account.

## Failure behavior

Invalid refs, missing or unreadable manifests, unknown plugins, duplicate
schema-v2 plugins, unresolved prompt files, and normal image validation errors
fail the build without publishing the requested ref.

## Related reference

- [Images](/docs/images)
- [Image and group lifecycle](/docs/images-and-groups)
- [Operator command reference](/docs/reference/commands#operator-commands)
