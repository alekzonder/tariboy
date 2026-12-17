# Echo

Echo is an optional module for the standalone runtime. Build it from the
directory containing go.work with Go 1.26.3 or later, Make and Python 3.

```sh
make build-module echo
```

The package in `bin/modules/echo/` contains the executable and `module.json`.
The build does not install or start anything. To build another example, put
its Go main module and manifest under `examples/modules/<name>/` and pass that
name as the only argument to `make build-module`. Choose a module name
that does not collide with an existing Make target.

## Try it with the Go host

Run `bash scripts/echo-test.sh` from the directory containing go.work. This builds a
temporary copy, installs it in an isolated runtime, approves the permissions
and enables the module. It also builds a second process to call Echo through
the host. See [the standalone host](../../../scripts/testdata/echo-host/main.go)
for the Go API.

The command `echo ping` and agent tool `echo.ping` both call
`echo.messages.ping` with `{}` and receive `"pong"`. Grant the agent
`echo.ping` and include it in the image capabilities to run
`ttool echo.ping '{}'` inside an iteration.

Echo subscribes to `core.agent.created` and uses `core.mail.send` to send
each new agent one greeting from `module:echo`. The mail key is the stable
event ID so a replay after restart cannot duplicate a greeting. A cursor
reset is acknowledged without scanning existing agents. If the recipient
was deleted before replay, Echo acknowledges the event and moves on.
Other mail failures leave the event pending for retry.

Only install trusted programs. [Protocol permissions](../../../libs/moduleproto/README.md)
limit RPC access and do not sandbox the process.

## Count steps

Run `tariboy echo count --steps 5 --delay-ms 100 --detach` with Echo enabled.
Use `tariboy operation follow ID` to see progress and the final
`{"count":5}`. The command accepts 1–10000 steps and a delay of
0–60000 milliseconds per step. With the image and agent capability
`echo.count`, `ttool echo.count '{"steps":5}'` calls the same handler
synchronously. Keep synchronous calls within the 30-second RPC deadline.
