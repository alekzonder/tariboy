import { expect, test } from "vitest";
import { mergePages } from "./pages";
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
