# Tariboy module SDK

Build a protocol 2 module with Go 1.26.3 or later on Linux or macOS.
The [echo example](examples/echo) needs no daemon to test or print its manifest.

## Start a separate project

From a checkout of a **published commit** that contains the SDK, copy only
the example sources. Go resolves the commit to a pseudo-version. Commit the
resulting `go.mod` and `go.sum` in your project.

```bash
sha=$(git rev-parse HEAD)
project=$(mktemp -d)
cp sdk/examples/echo/*.go "$project/"
cd "$project"
export GOWORK=off
go mod init example.org/echo
go get "github.com/alekzonder/tariboy/sdk@$sha"
go mod tidy
go test ./...
go build -o echo .
mkdir package
cp echo package/
./echo manifest > package/module.json
```

[Install the package](https://alekzonder.github.io/tariboy/architecture/modules#operating-modules) on a host that
supports `module.json`. Earlier packages keep their original manifest name.
If both names are present their contents must be byte-for-byte identical.
The host supplies `TARIBOY_MODULE_NAME`, `TARIBOY_MODULE_SOCKET`,
`TARIBOY_MODULE_WORKDIR`, `TARIBOY_MODULE_TOKEN` and their legacy aliases.
The SDK also accepts the aliases alone and rejects conflicting values.

The example uses `modkit.Main` to print the manifest or serve the module.
The operator command `echo.say` takes a required string `text`, returns it
and saves it in the module workdir. The private service `echo.last` accepts
`{}` and reads the saved message. The agent tool `GET /tools/echo?text=hello`
only echoes its input. The gateway requires the agent's `echo` capability.

Echo requests no core permissions. External modules cannot grant themselves
access to other modules with `modules.call:<module>`. To expose a typed service,
set `Public` on the result of `modkit.ServiceOf`. To call it with
`Client.CallService`, declare `services.call:<provider>:<service>` and have the
operator supply the matching `--grant` at each install or upgrade. See the
[install checks](https://alekzonder.github.io/tariboy/architecture/modules#install-checks)
before requesting permissions.

`modtest.New(t, m)` supplies the real module handler and an isolated
`modkit.Env`. Pass that environment to your startup callback before making
requests. The test core denies every call with HTTP 403. The test host
doesn't enforce gateway capabilities or simulate installation.

## Run two modules together

Build the [counter](examples/counter) and [mirror](examples/mirror) from
the SDK directory. To build each in its own Go project, use the same
steps as for echo and copy both the Go and SQL files.

```bash
packages=$(mktemp -d)
for name in counter mirror; do
  mkdir "$packages/$name"
  go build -o "$packages/$name/$name" "./examples/$name"
  "$packages/$name/$name" manifest > "$packages/$name/module.json"
done
```

On an isolated host, use the [install command](https://alekzonder.github.io/tariboy/architecture/modules#install-enable-disable-and-remove)
for each directory in order, with these flags.

| Directory | Flags |
| --- | --- |
| `"$packages/counter"` | `--grant events.publish:module.counter.added` |
| `"$packages/mirror"` | `--grant events.subscribe:module.counter.added --grant services.call:counter:counter.snapshot` |

Run `tariboy counter add` once. `tariboy mirror live` reads the typed
snapshot immediately. `tariboy mirror read` returns the local count, which
catches up as events arrive. `tariboy counter status` reports the latest
increment and the last one acknowledged by the host. While counter is
disabled the local read still works and the live query returns
`503 module_unavailable`.

Keep both workdirs across updates. This example uses a single increasing
sequence of IDs for the life of the counter. If your application allows
a reset, give each new sequence a unique identity and reconcile it with
readers before applying new increments.

## Add module screens

The [Greeter example](examples/greeter/main.go) declares a page, an agent
tab and a settings form in a protocol 2 manifest. To try it from the SDK
directory, point your CLI and app at the same isolated test daemon with
a stopped agent. Review the code before granting permission. The executable
runs under the daemon's account.

```bash
package=$(mktemp -d)
GOWORK=off go build -o "$package/greeter" ./examples/greeter
"$package/greeter" manifest > "$package/module.json"
tariboy module install "$package" --grant ui.display
```

1. In **Modules**, open **Greeting · greeter** and choose **Show greeting**.
   A fresh installation returns **Hello**.
2. In **Settings → Modules**, open **Greeting preferences · greeter**.
   Enter **Bonjour** and choose **Save greeting**.
3. In the agent workspace, open **Welcome · greeter** and choose
   **Greet agent**. Check the greeting and agent name.
4. Run `tariboy module disable greeter` and wait for the tab to disappear.
   Run `tariboy module enable greeter`. The open screen returns on refresh.
   Choose **Greet agent** again to read **Bonjour** from the module workdir.

For an automated check from the repository root, run
`(cd ui && npm run test:tasks-browser -- -g greeter)` with Playwright's
Chromium installed. The test starts its own isolated daemon.

### Declare your own actions

Add `protocol.PermUIDisplay` to `Manifest.Permissions` and set `Manifest.UI`
with `modkit.NewUI`. For example, Greeter connects its page to a command
without arguments.

```go
modkit.NewUI(protocol.UIScreen{
    ID: "greeting", Slot: protocol.UISlotPage, Title: "Greeting",
    Actions: []protocol.UIAction{
        {ID: "show", Label: "Show greeting", Command: "greeter.show"},
    },
})
```

- Choose `UISlotPage`, `UISlotAgent` or `UISlotSettings` from `protocol`.
  Give each screen a unique ID and each action a unique ID within its screen.
  Use module names up to 64 bytes for IDs and field names.
- Register a visible operator command on your module with an HTTP route and
  `modkit.WithResult[protocol.UIResult]`. Actions reference the command path.
  They cannot target arbitrary URLs, system paths or other modules.
- Provide one `protocol.UIField` per plain string argument in display order.
  Match its name and required flag exactly. Omit blank optional values.
  On agent tabs declare a required string argument `agent` and leave it out
  of the form. The host supplies the selected agent's name.
- Return a `protocol.UIResult` with a message and up to 32 labeled
  `protocol.UIItem` values. Validate inputs in the handler too, since
  operators can call the command directly. Keep saved preferences in the
  module. Never ask for secrets or files.
- Version 1 accepts up to 16 screens, 16 actions per screen and 16 fields
  per action. The declaration and result each fit in 64 KiB. Use single-line
  UTF-8 text. Titles, labels and command paths allow 128 bytes, descriptions
  1024, inputs, messages and values 4096. The app displays markup as text.
  It runs no module scripts.

The operator must grant `ui.display` for the exact manifest at each install
or upgrade. It gives no extra data permissions. The host rejects malformed
version 1 declarations and skips screens of unsupported versions while
keeping commands available. See [module screens](https://alekzonder.github.io/tariboy/architecture/modules#module-screens)
for the API and registration lifetime.

## Check the SDK from the repository root

```bash
(cd sdk && go mod download)
make sdk-check
bash scripts/sdk-consumer-test.sh
```

The script needs Python 3. It packages the working SDK in a temporary file
proxy and tests echo, counter, mirror and greeter as separate projects with a fresh
module cache. After the
dependency download, the local check works offline. To check a published
commit over the network, run `bash scripts/sdk-consumer-test.sh "$(git rev-parse HEAD)"`
from that checkout.
