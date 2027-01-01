import { render, screen, cleanup } from "@testing-library/react";
import { afterEach, test, expect, vi } from "vitest";
import { Ledger } from "./layouts";
import { Detail } from "./detail";

afterEach(cleanup);

test("zero and signed importance remain visible across the queue and detail pane", () => {
  const task = {
    key: "DEV-8",
    title: "Investigate",
    queue: "DEV",
    description: "",
    priority: "P1",
    status: "Open",
    assignee: "retired",
    importance: BigInt(0),
  };
  const open = vi.fn();
  render(
    <Ledger
      tasks={[task, { ...task, key: "DEV-9", importance: BigInt(-5) }]}
      selected={task}
      open={open}
      close={vi.fn()}
      detail={
        <Detail
          task={task}
          agents={["alice"]}
          open={open}
          assign={vi.fn()}
          message=""
        >
          {[]}
        </Detail>
      }
    />,
  );
  expect(screen.getByText("Importance 0")).toBeTruthy();
  expect(screen.getByLabelText("Importance 0")).toBeTruthy();
  expect(screen.getByLabelText("Importance -5")).toBeTruthy();
  expect((screen.getByLabelText("Assignee") as HTMLSelectElement).value).toBe(
    "retired",
  );
});

test("long ranks remain readable in the summary instead of wrapping every few digits", () => {
  const task = {
    key: "DEV-8",
    title: "Investigate",
    queue: "DEV",
    description: "",
    priority: "P1",
    status: "Open",
    assignee: "",
    importance: BigInt("-9223372036854775808"),
  };
  render(
    <Ledger tasks={[task]} open={vi.fn()} close={vi.fn()} detail={null} />,
  );
  expect(screen.getByText("Importance -9223372036854775808")).toBeTruthy();
  expect(
    screen.getByTitle(
      "Priority, then Importance (0 before 1), then oldest task",
    ),
  ).toBeTruthy();
});
