# Tariboy

This root builds the existing distribution. The [independent next runtime](next/README.md) builds with `make -C next build` and uses separate state.

**The control plane for autonomous coding agents.**

Define reusable images, run coding agents interactively, and let Autopilot
carry the work forward. Bring agents together when the job needs a team —
locally or on remote hosts, from one desktop app.

**Image → Agent → Interactive → Autopilot → Team**

[Get started](https://alekzonder.github.io/tariboy/quickstart) ·
[Documentation](https://alekzonder.github.io/tariboy/) ·
[Development](https://alekzonder.github.io/tariboy/development)

> **Alpha:** Tariboy is under heavy development. APIs, workflows,
> and configuration may change without notice. The alpha onboarding path is
> macOS 12+ on Apple Silicon, with remote Linux x86_64/aarch64 or Apple Silicon macOS hosts over
> SSH. A signed Android APK (arm64) ships with each release and connects to a
> daemon port you forward to the phone; see
> [Remote hosts](https://alekzonder.github.io/tariboy/remote-hosts#android-app)
> and [Android release APK](https://alekzonder.github.io/tariboy/android-release).

## From one agent to a team

### 1. Image — define how an agent works

Package capabilities, Agent Skills, and an ordered prompt template into a reusable
image. Build from a directory containing `Tariboyfile.yaml`, inspect exactly
what the agent will receive, and export runnable images to another host.

In a full installation the daemon uses Stores to set up `tariboy/basic`.
You can also build a role-specific image. Configure the harness, model and
effort on the agent.

[Explore images →](https://alekzonder.github.io/tariboy/images)

### 2. Agent — give the image a place to work

Create a named agent from an image. Choose its host, working directory,
harness, model, and runtime settings. Use Claude Code, Codex, OpenCode, or
the Cursor CLI installed on that host, and keep each agent independently configured.

[Create your first agent →](https://alekzonder.github.io/tariboy/quickstart#4-create-an-agent)

### 3. Interactive — work with the agent directly

Open Terminal to guide the agent in a live session. Provide instructions and
follow the work as it runs. Start and Stop turn the whole agent on and off.

For an ordinary terminal session without image instructions, choose
`bare:latest`. It does not support Autopilot.

[Start an interactive session →](https://alekzonder.github.io/tariboy/quickstart#5-use-terminal)

### 4. Autopilot — let work continue

Run bounded iterations on a timer or in response to durable messages. Inspect
triggers, outcomes, usage, and cost; set budgets and deadlines; stop the agent
or kill current work when needed.

Autopilot is managed by the host daemon. Closing the desktop app does not stop
it or delete the agent's data.

[Configure Autopilot →](https://alekzonder.github.io/tariboy/autopilot)

### 5. Team — coordinate agents around shared work

Bring independently configured agents together with a lead and group
mail. Use Native Tasks to decompose work, delegate it, track progress, and
keep questions and answers attached to the task.

Copy team configuration as compose YAML or export a portable team archive.
Transfer runnable images separately; keep their original sources for rebuilds.

[Build a team →](https://alekzonder.github.io/tariboy/images-and-groups) ·
[Organize tasks →](https://alekzonder.github.io/tariboy/tasks)

## Get started

You need an Apple Silicon Mac running macOS 12+, `Tariboy_0.500.0_aarch64.dmg` and
its checksums from the matching GitHub Release, and a supported harness
installed where your agent will run. Remote use also needs a Linux x86_64/aarch64 or Apple Silicon macOS host
reachable through your existing SSH configuration.

1. **Install Tariboy.** Verify the checksum, move the app to Applications, and
   open it. Follow the [quickstart](https://alekzonder.github.io/tariboy/quickstart) for the alpha
   signing instructions.
2. **Choose a host and image.** Keep the local host or add an SSH host. At its
   first start, the daemon registers the `tariboy` Store and builds
   `tariboy/basic` for you. You can also build another Store image.
3. **Create an agent.** On the home screen, type the folder of your repository
   and click **Start agent**. The detected coding tool is selected, and the
   agent opens on Terminal. Set its loop interval when you are ready, then grow
   into a team.

[Follow the ten-minute quickstart →](https://alekzonder.github.io/tariboy/quickstart)

### Build from source

The control plane requires Go 1.26; agent skill scripts require Python 3.
Desktop builds also need Node.js/npm, Rust, and native Tauri prerequisites.
A daemon host needs `tmux`, `bash`, `python3`, `git` and one agent
harness; the daemon status reports `error` with the missing tools.
See the [development guide](https://alekzonder.github.io/tariboy/development#prerequisites) for setup.

```bash
make build
./bin/tariboy version
./bin/tariboy --help
```

`make build` also builds `bin/tbox`, a standalone runner with no daemon that
builds an image from a directory or a Store and starts it in an ordinary
Claude Code, Codex or OpenCode session. By default it shares the local daemon’s
images, Stores and source cache under `~/.tariboy`. Set `TARIBOY_BASE_DIR` to
move them together or `TBOX_HOME` to isolate tbox. It ships with each release at the same
version and is installed on servers together with `tariboy` and
`tmail`. See [tbox](https://alekzonder.github.io/tariboy/binaries/tbox).

The core runs agents, iterations, mail and the AI proxy. The full build
adds eight supervised **modules** beside `tariboyd`. `tariboy-module-tasks`
runs Native Tasks, Goal and workflows with its own database.
`tariboy-module-scripts` runs agent scripts. `tariboy-module-assessments`
stores assessments and computes metrics on request. `tariboy-module-stores`
manages image and workflow sources, automatic builds, runnable image transfers
and the `image-creator` tool. `tariboy-module-compose` handles team imports,
exports and first-run setup. `tariboy-module-scheduler` manages scheduled
mail and calendar-based iterations. `tariboy-module-groups` manages
membership, leads and shared files. `tariboy-module-telegram` bridges Telegram
forum topics and agent mail through the private module API.
`make build-core` builds the four core programs.
The core can build from a directory and run published images on its own.
`tariboyd --modules=off` skips all modules. See
[Core and modules](https://alekzonder.github.io/tariboy/architecture/modules).

For native Desktop packages, follow the
[Desktop build instructions](https://alekzonder.github.io/tariboy/development#rust-desktop-host).
The [CLI reference](https://alekzonder.github.io/tariboy/reference/commands) covers automation and
advanced operations, including `tariboy tasks` for Native Tasks.

## Documentation

| I want to… | Read |
| --- | --- |
| Run my first agent | [Quickstart](https://alekzonder.github.io/tariboy/quickstart) |
| Package prompts, skills, and capabilities | [Images](https://alekzonder.github.io/tariboy/images) |
| Run work autonomously | [Autopilot](https://alekzonder.github.io/tariboy/autopilot) |
| Coordinate a team | [Images & groups](https://alekzonder.github.io/tariboy/images-and-groups) |
| Delegate and track work | [Tasks](https://alekzonder.github.io/tariboy/tasks) and [Task workflows](https://alekzonder.github.io/tariboy/task-workflows) |
| Connect a remote host | [Remote hosts](https://alekzonder.github.io/tariboy/remote-hosts) |
| Extend agent capabilities | [Modules](https://alekzonder.github.io/tariboy/modules) |
| Understand the control plane | [Architecture](https://alekzonder.github.io/tariboy/architecture) and [Binaries](https://alekzonder.github.io/tariboy/binaries) |
| Set limits or troubleshoot | [Security & controls](https://alekzonder.github.io/tariboy/security-controls) and [Support](https://alekzonder.github.io/tariboy/support) |

## Development

Start with the canonical [contributor guide](https://alekzonder.github.io/tariboy/development) for
the repository map, prerequisites, verification matrix, and generated-artifact
rules. Coding agents must also follow [AGENTS.md](AGENTS.md).

After installing the dependencies described in the guide, run the fast checks:

```bash
make check
```

Never test against the live `~/.tariboy`, `~/.tariboyd`, or
`127.0.0.1:9990`. Use the guide's isolated test environments.

## Safety and control

Each host runs its own `tariboyd`, which owns core state and agent execution.
HTTP listeners bind loopback; remote access uses system OpenSSH forwarding and
the user's host verification. Pause prevents new autonomous iterations;
Kill stops current work. Quitting the app leaves daemons running.

**This release requires a clean installation.** Start each host with a new,
empty base directory. Keep earlier installations and their data separate.
The daemon refuses an incompatible database before schema changes or cleanup.
There is no in-place conversion. Rebuild earlier modules and images from
source for the current contracts as needed. Reuse the new directory on restart.

Read [Security & controls](https://alekzonder.github.io/tariboy/security-controls) before onboarding
others, and use the [Support guide](https://alekzonder.github.io/tariboy/support) for diagnostics.

## The name

Tariboy takes its name from the Indonesian *tukang tari*: the boy who sets the
rhythm for rowers in *Pacu Jalur* boat races. Tariboy sets the workflow rhythm
for agents and agent teams.
