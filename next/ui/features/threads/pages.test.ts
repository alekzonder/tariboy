import { renderHook } from "@testing-library/react";
import { vi, expect, test } from "vitest";
import { mergePages, useThreadPages } from "./pages";
import type { CoreThreadGetResult } from "@tariboy/core-client";

test("pages across servers with equal timestamps and IDs, in both directions", () => {
  const page = (offset: number, rank: number) =>
    ["B", "A"].map((serverId) => ({
      serverId,
      value: {
        total: 50,
        offset,
        rank,
        projects: [],
        items: Array.from(
          { length: 20 },
          (_, i) =>
            ({
              id: String(100 + offset + i),
              updated_at: "2026-01-01T00:00:00Z",
            }) as CoreThreadGetResult,
        ),
      },
    }));
  const first = mergePages(page(0, 0));
  expect(first.count).toBe(5);
  expect(first.rows).toHaveLength(20);
  expect(first.rows[0].serverId).toBe("A");
  const second = mergePages(page(0, 10), {
    ...first.rows[19],
    direction: "next",
  });
  expect(second.rows[0].thread.id).toBe("110");
  expect(
    mergePages(page(0, 10), { ...second.rows[0], direction: "previous" }).rows,
  ).toEqual(first.rows);
  expect(
    mergePages(page(0, 10), { ...second.rows[0], direction: "at" }).page,
  ).toBe(1);
});
const watch = vi.hoisted(() => vi.fn());
vi.mock("@tariboy/ui-sdk", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tariboy/ui-sdk")>()),
  useWorkspaceWatch: watch,
}));
test("retains the page only while the same profile changes cursor", () => {
  const thread = { id: "42", updated_at: "now" } as CoreThreadGetResult;
  const page = {
    serverId: "A",
    value: { total: 1, rank: 0, offset: 0, items: [thread] },
  };
  const pending = { data: [], errors: [], isLoading: true };
  watch
    .mockReturnValueOnce({ ...pending, data: [page], isLoading: false })
    .mockReturnValue(pending);
  const view = renderHook(
    ({ key, selected }) =>
      useThreadPages(key, selected ? { thread, serverId: "A" } : undefined),
    { initialProps: { key: "A", selected: true } },
  );
  view.rerender({ key: "A", selected: false });
  expect(view.result.current.rows).toHaveLength(1);
  view.rerender({ key: "B", selected: false });
  expect(view.result.current.rows).toHaveLength(0);
  watch
    .mockReturnValueOnce({ ...pending, data: [page], isLoading: false })
    .mockReturnValueOnce({ ...pending, isLoading: false });
  view.rerender({ key: "B", selected: true });
  view.rerender({ key: "B", selected: false });
  expect(view.result.current.rows).toHaveLength(0);
  view.unmount();
});
test("an empty or failed server never hides another server's pending page", () => {
  const value = {
    total: 1,
    rank: 0,
    offset: 0,
    items: [{ id: "42", updated_at: "now" }],
  };
  const pending = { data: [], errors: [], isLoading: true };
  watch
    .mockReturnValueOnce({
      data: ["A", "B"].map((serverId) => ({ serverId, value })),
      errors: [],
      isLoading: false,
    })
    .mockReturnValueOnce({
      ...pending,
      errors: [{ serverId: "A", error: new Error("offline") }],
    })
    .mockReturnValueOnce({
      ...pending,
      data: [{ serverId: "A", value: { ...value, total: 0, items: [] } }],
    })
    .mockReturnValueOnce({ ...pending, isLoading: false });
  const view = renderHook(() => useThreadPages("workspace"));
  for (const i of [1, 2]) {
    view.rerender();
    expect(
      view.result.current.rows.map((r) => r.serverId),
      String(i),
    ).toEqual(["B"]);
  }
  view.rerender();
  expect(view.result.current.rows).toHaveLength(0);
  view.unmount();
});

test("switching within a visible page keeps its subscription during get and status changes", () => {
  const a = { id: "42", updated_at: "a" } as CoreThreadGetResult;
  const b = { id: "43", updated_at: "b" } as CoreThreadGetResult;
  watch.mockReset().mockReturnValue({
    data: [
      {
        serverId: "A",
        value: { total: 2, rank: 0, offset: 0, items: [a, b] },
      },
    ],
    errors: [],
    isLoading: false,
  });
  const view = renderHook(
    ({ thread }: { thread?: CoreThreadGetResult }) =>
      useThreadPages("workspace", thread && { serverId: "A", thread }),
    { initialProps: { thread: undefined } as { thread?: CoreThreadGetResult } },
  );
  view.rerender({ thread: a });
  view.rerender({});
  view.rerender({ thread: b });
  view.rerender({ thread: { ...b, updated_at: "now" } });
  expect(watch.mock.calls.map(([, params]) => params)).toEqual(
    Array(watch.mock.calls.length).fill({ limit: 20 }),
  );
  view.unmount();
});
