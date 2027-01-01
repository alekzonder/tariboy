# Tariboy

Run these commands from `next/`. From its parent use `make -C next build` or `make -C next check`. Binaries go to `next/bin/`. The default installation prefix is `~/.local/tariboy-next`. The daemon uses `~/.tariboy-next`. Use a fresh shell without older TARIBOY_* overrides. Use explicit binary paths when running both versions.

Run coding agents from [local or registry-backed OCI images](docs/docs/images/index.mdx), give them a terminal and let them
exchange mail. Embed the [Go runtime](core/README.md) directly or operate
it through a local daemon and CLI. Both work without installed modules.

**Breaking change.** Start with an empty data directory when switching from
the original distribution. Earlier storage formats, commands, APIs, desktop
clients and modules are incompatible. Never add a VERSION marker to existing
data. Keep previous installations separate.
Within storage format 2, [SQLite migrations](docs/docs/architecture/state-model.mdx#transactions)
run automatically on open. Use Tariboyfile schema 4 or 5. Docker Engine is unnecessary.

## Start a private daemon

On Linux or macOS, use Make and Go 1.26 or later (see `go.mod` for the minimum patch).
From the directory containing go.work,
run these commands in a fresh shell with no Tariboy configuration overrides.
Keep the same shell and paths for this session.

```bash
make build-core
export PATH="$PWD/bin:$PATH"
demo=$(mktemp -d /tmp/tb.XXXXXXXX)
export TARIBOY_BASE_DIR="$demo/data" TARIBOY_RUNTIME_DIR="$demo/run"
tariboy version
tariboy help agent create
tariboy daemon start
tariboy daemon status
tariboy --json agent list
```

The empty list means the daemon is ready. Open the [interactive workspace](docs/docs/binaries/operator-cli.mdx#interactive-workspace) with `tariboy tui` or continue with the
[quickstart](docs/docs/quickstart.mdx) to build your first image and run
an agent. Finish with `tariboy daemon stop` in the same shell. The CLI
never starts a daemon implicitly. Stop active agents separately if you
want their work to end.

Threads include standalone work and agent conversations. Each agent wake
records a separate iteration with its trigger and thread ID. See
`tariboy thread list --agent NAME` and `tariboy iteration list NAME`.
This experimental layout requires a clean data directory. There is no
migration of earlier agent sessions.

New Codex, Claude Code and OpenCode agents start a fresh session per iteration.
Use `--session-policy persistent` to resume or `--execution-mode exec` for
a one-shot command. See [execution modes](docs/docs/architecture/iteration-loop.mdx#execution-modes).
To include local tools in a role, try the [schema 5 MCP example](docs/docs/images/index.mdx#local-mcp-servers).
Review the whole image before assignment. Its servers run with your OS permissions.

## Distribution

`make build` and `make build-core` build four programs in `bin/`.
Keep them together. On a managed Linux installation, [make install](docs/docs/development.mdx#install-from-main)
fetches and deploys origin/main and restarts the running daemon. Use
`make install PREFIX="$HOME/.local/tariboy-next"` for a separate local build.
The repository version is `0.933.0`.

| Program | Role |
| --- | --- |
| `tariboy` | Operator CLI, offline help and local daemon control |
| `tariboyd` | Runtime host, JSON-RPC endpoint and local AI proxy for every model run |
| `tariboy-shim` | Supervises one iteration across daemon restarts |
| `tariboy-mail` | Supplies the agent's local mail command |

Sign in with the provider CLI on the daemon host. The [local AI proxy](docs/docs/architecture/ai-proxy.mdx)
starts automatically and records usage and request bodies. These files can
contain sensitive data. Set `proxy.transcript_bodies: false` to keep only metadata and usage.

Use [Tasks and Goal](docs/docs/modules/tasks.mdx) to delegate work through Mail.
Build its optional server and ttasks client with `make build-module tasks`.
Build [Library](docs/docs/modules/index.mdx#library) with `make build-module library` to manage sources, insert Markdown prompts and connect skills and MCP servers. The package includes its Web UI extension.
Try [Echo](docs/docs/modules/index.mdx) with `make build-module echo`.
Only install trusted modules. They execute with your OS permissions.

## Development

Read [AGENTS.md](AGENTS.md), the [contributor guide](docs/docs/development.mdx)
and [architecture](docs/docs/architecture/index.mdx). Run `make check`.
Never test against live `~/.tariboy`, `~/.tariboyd`, `~/.tariboy-next` or `127.0.0.1:9990`.

## The name

Tariboy takes its name from the Indonesian *tukang tari*: the boy who sets the
rhythm for rowers in *Pacu Jalur* boat races. Tariboy sets the workflow rhythm
for agents and agent teams.
