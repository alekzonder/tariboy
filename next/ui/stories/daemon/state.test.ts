import { expect, test, vi } from "vitest";
import { RpcError, type RpcClient } from "@tariboy/client";
import { settingsFor, values } from "../../workbench/daemon/state";

const draft = { "logging.level": "debug" };
async function setup() {
  const call = vi.fn().mockResolvedValue({ instance: "a", revision: "1" });
  const settings = settingsFor({ call } as unknown as RpcClient);
  await settings.request("read");
  settings.store.setState({ changes: draft, dialog: "Review changes" });
  return { ...settings, call };
}

test("permission loss clears cached settings and edits", async () => {
  const { request, store, call } = await setup();
  call.mockRejectedValueOnce(new RpcError(-32003, "private"));
  await request("save", draft);
  expect(store.getState()).toMatchObject({
    snapshot: undefined,
    changes: {},
    dialog: undefined,
    error: "denied",
  });
});

test("a rejected save leaves review open and hides raw errors", async () => {
  const { request, store, call } = await setup();
  call.mockRejectedValueOnce(new RpcError(-32000, "private"));
  await request("save", draft);
  expect(store.getState()).toMatchObject({
    changes: draft,
    dialog: "Review changes",
    error: "save",
  });
  await request("save", draft);
  expect(store.getState()).toMatchObject({
    changes: {},
    dialog: undefined,
    error: undefined,
  });
});

test.each([new Error("private"), new RpcError(-32001, "private")])(
  "a lost response or conflict requires a read before writing again",
  async (error) => {
    const { request, store, call } = await setup();
    call.mockRejectedValueOnce(error);
    await request("save", draft);
    expect(store.getState().dialog).toBeUndefined();
    await request("save", draft);
    expect(call).toHaveBeenCalledTimes(2);
    await request("read");
    expect(store.getState()).toMatchObject({
      changes: draft,
      error: undefined,
    });
  },
);

test("late settings responses cannot replace a new snapshot after access is revoked", async () => {
  const { request, store, call, deny } = await setup();
  const late = Promise.withResolvers<{ instance: string }>();
  call.mockReturnValueOnce(late.promise);
  const pending = request("read");
  deny();
  await request("read");
  late.resolve({ instance: "old" });
  await pending;
  expect(store.getState().snapshot?.instance).toBe("a");
});

test("diagnostic selectors reflect server defaults and mixed-case YAML levels", () => {
  expect(
    values({
      "logging.console.output": "",
      "logging.console.level": "",
      "telemetry.local.log_level": "INFO",
      "telemetry.otlp.log_level": "WaRn",
    }),
  ).toMatchObject({
    "logging.console.output": "stderr",
    "logging.console.level": "warn",
    "telemetry.local.log_level": "info",
    "telemetry.otlp.log_level": "warn",
  });
});
