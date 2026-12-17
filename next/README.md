# Isolated daemon

Build from the repository root with
`go build -C next -o ../bin/next/ ./cmd/...`. Start tariboyd explicitly
in the foreground. Use a new absolute data path for testing. Run
`python3 scripts/daemon-test.py` for the private loopback smoke test.

The server resolves command flags first, then environment variables, then
a single optional YAML file and finally defaults. The default file is
config.yaml in the initial base directory. Use --config or TARIBOY_CONFIG
for an external file. A base_dir inside it never triggers another read.
Use --help to see all flags. Environment names use TARIBOY_ and the
upper-case flag name with underscores replacing hyphens.

```yaml
base_dir: /absolute/path/to/new/data
runtime_dir: /tmp
shim_bin: tariboy-shim
mail_bin: tariboy-mail
proxy:
  enabled: false
```

By default the base is ~/.tariboy and runtime_dir is /tmp. The server
adds a private subdirectory for the user and base under runtime_dir.
Keep these paths stable across restarts. Helper executables default to
siblings of tariboyd with fallback to PATH. Explicit helper names use
PATH. Use absolute paths to select other executables.

The base must be absent, empty, or contain the supported VERSION file.
An old unversioned installation requires manual removal before reuse.
Stop all storage users and save important data first. Deleting the base
destroys shared tbox images, agents, mail and module state.

The private Unix endpoint is always available during operation. To
enable additional loopback TCP, set listen and token_file. Store secrets
outside config.yaml in private files with mode 0600. See the
[operator registry](internal/api/README.md) and
[transport](internal/daemon/transport/README.md) for wire details.

Enable proxy.enabled only with provider access. Supply proxy.openai_key_file
or proxy.anthropic_key_file. Optional proxy.openai_url and proxy.anthropic_url
select upstreams. Configure input_per_million and output_per_million,
agent_budget and iteration_budget under proxy for cost accounting and
admission. See [proxy limits](../libs/aiproxy/README.md). Requests may
fail during restart. The server restores active leases on the same port
when proxying resumes.

For local lifecycle control the daemon publishes daemon.json under its
private runtime directory before starting background work. Verify the
PID and instance against daemon.status. Only Unix HTTP accepts the private
daemon.shutdown method with the current instance string. This avoids
closing the requesting WebSocket before replying.

## Operator CLI

Build the four programs with `make build-next BINDIR=/absolute/output`.
Place global flags before the command. No client command implicitly starts
the server. Example for a fresh root with the programs on PATH

```sh
export TARIBOY_BASE_DIR="$(mktemp -d)"
tariboy version
tariboy help agent create
tariboy daemon start
tariboy --json agent list
tariboy --watch agent list
tariboy daemon stop
```

Use Ctrl+C to stop watching. Start a new watch after a disconnect. For
interactive iterations use `tariboy iteration attach ID` and Ctrl+] to
detach. Use `source <(tariboy completion bash)` for Bash completions.
After command schema changes run `go generate -C next ./internal/cli/remote`
and commit the generated offline catalog. Tests check for drift.

`tariboy config show`, `config validate`, `paths`, `doctor` and
`daemon start|stop|status|restart|logs` run locally. Logs show the last
64 KiB. If a daemon transition times out, check status before retrying.
Set TARIBOY_RPC_URL to http://127.0.0.1:PORT/rpc and supply --token-file
to direct operator RPCs, watches and terminal access to a loopback listener.

Build a separate example with `make build-module echo` and install with
`tariboy module install ./bin/modules/echo`. Review the permissions before
confirming. To automate approval, pass the exact permissions JSON in
--approved. Enable with `tariboy module enable echo`, then use
`tariboy echo ping` or `tariboy rpc call echo.messages.ping '{}'`.
Use `rpc methods`, `rpc describe METHOD` and `rpc watch METHOD JSON`
to inspect or watch supported reads. Module commands disappear when
disabled. Uninstall retains module data unless --purge is explicit.
