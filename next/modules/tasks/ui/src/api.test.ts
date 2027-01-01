import { expect, test, vi } from "vitest";
import type { RpcClient } from "@tariboy/client";
import { taskList, pages, changeGrants, statusLabel, statusCode } from "./api";

test("read short pages until empty without sending reload to RPC", async () => {
  const call = vi
    .fn()
    .mockResolvedValueOnce([{ key: "A-1" }])
    .mockResolvedValueOnce([{ key: "A-2" }])
    .mockResolvedValueOnce(null);
  const tasks = await taskList.bind({ call } as unknown as RpcClient)({
    assignee: "mia",
    reload: 1,
  });
  expect(tasks.map((t) => t.key)).toEqual(["A-1", "A-2"]);
  expect(call.mock.calls.map((c) => c[1])).toEqual(
    [0, 1, 2].map((offset) => ({ assignee: "mia", offset, limit: 100 })),
  );
});
test("reject a moving page instead of rendering duplicates", async () => {
  await expect(
    pages(
      async ({ offset }) => (offset < 2 ? [{ key: "A-1" }] : []),
      (t) => t.key,
    ),
  ).rejects.toThrow("changed");
});

test("status labels round-trip including waiting for subtasks", () => {
  for (const code of [
    "waiting_subtasks",
    "cancelled",
    "waiting",
    "open",
    "in_progress",
    "done",
  ])
    expect(statusCode(statusLabel(code))).toBe(code);
  expect(statusLabel("waiting_subtasks")).toBe("Waiting for subtasks");
});
test("apply membership changes only once and stop at first failure", async () => {
  const write = vi
    .fn()
    .mockResolvedValueOnce(undefined)
    .mockRejectedValueOnce(Error("offline"));
  await expect(
    changeGrants(["a", "b"], ["b", "c", "d"], write),
  ).rejects.toThrow("offline");
  expect(write.mock.calls).toEqual([
    ["remove", "a"],
    ["add", "c"],
  ]);
});
