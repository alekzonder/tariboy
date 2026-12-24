import { expect, test, vi } from "vitest";
import { RpcError } from "@tariboy/client";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import { removeTestThread } from "./daemons";

const ready: CoreThreadGetResult = {
  id: "test",
  run_id: "run",
  status: "ready",
  created_at: "",
  updated_at: "",
  cwd: "/test",
  harness: "opencode",
  history: "supported",
  resume: "supported",
};
const active = { ...ready, request_id: "request", status: "permission" };

test("teardown cancels the observed turn once and waits for idle before removal", async () => {
  const get = vi
    .fn()
    .mockResolvedValueOnce(active)
    .mockResolvedValueOnce({ ...active, status: "cancelling" })
    .mockResolvedValue(ready);
  const cancel = vi.fn(async () => ({}));
  const remove = vi.fn(async () => {
    expect(get).toHaveBeenCalledTimes(3);
    return {};
  });
  await removeTestThread({ get, cancel, remove }, ready.id);
  expect(cancel).toHaveBeenCalledExactlyOnceWith({
    id: "test",
    run_id: "run",
    request_id: "request",
  });
  expect(remove).toHaveBeenCalledExactlyOnceWith({ id: "test" });
});

test("teardown surfaces cancellation failures", async () => {
  const get = vi.fn(async () => active);
  const cancel = vi.fn().mockRejectedValue(new Error("cancel failed"));
  const remove = vi.fn(async () => ({}));
  await expect(
    removeTestThread({ get, cancel, remove }, ready.id),
  ).rejects.toThrow("cancel failed");
  expect(remove).not.toHaveBeenCalled();
});

test("teardown removes a turn that finished between get and cancel", async () => {
  const get = vi.fn().mockResolvedValueOnce(active).mockResolvedValue(ready);
  const cancel = vi.fn().mockRejectedValue(
    new RpcError(-32000, "Session busy", {
      error: { code: "thread.busy" },
    }),
  );
  const remove = vi.fn(async () => ({}));
  await removeTestThread({ get, cancel, remove }, ready.id);
  expect(get).toHaveBeenCalledTimes(2);
  expect(cancel).toHaveBeenCalledOnce();
  expect(remove).toHaveBeenCalledExactlyOnceWith({ id: ready.id });
});

test("teardown never repeats a cancellation with an uncertain result", async () => {
  const get = vi.fn(async () => active);
  const uncertain = new RpcError(-32000, "Delivery uncertain", {
    error: { code: "thread.uncertain" },
  });
  const cancel = vi.fn().mockRejectedValue(uncertain);
  const remove = vi.fn(async () => ({}));
  await expect(
    removeTestThread({ get, cancel, remove }, ready.id),
  ).rejects.toBe(uncertain);
  expect(cancel).toHaveBeenCalledOnce();
  expect(remove).not.toHaveBeenCalled();
});
