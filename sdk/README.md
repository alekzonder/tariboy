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

## Check the SDK from the repository root

```bash
(cd sdk && go mod download)
make sdk-check
bash scripts/sdk-consumer-test.sh
```

The script needs Python 3. It packages the working SDK in a temporary file
proxy and tests echo, counter and mirror as separate projects with a fresh module cache. After the
dependency download, the local check works offline. To check a published
commit over the network, run `bash scripts/sdk-consumer-test.sh "$(git rev-parse HEAD)"`
from that checkout.
