import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { TaskGoal } from "../src/task-goal";
import { tasks } from "./data";
afterEach(cleanup);

test("the goal is scoped to the current agent, accepts only eligible assignments and never submits the host form", async () => {
  const user = userEvent.setup();
  const pin = vi.fn(),
    reset = vi.fn(),
    submit = vi.fn();
  render(
    <form onSubmit={submit}>
      <TaskGoal
        agent="ben"
        rows={tasks}
        current="DEV-44"
        paused
        onPin={pin}
        onReset={reset}
      />
    </form>,
  );
  expect(screen.queryByLabelText("Agent")).toBeNull();
  expect(
    screen.getAllByRole("option").map((t) => (t as HTMLOptionElement).value),
  ).toEqual(["DEV-44", "DEV-47", "OPS-9"]);
  await user.selectOptions(screen.getByLabelText("Task to pin"), "DEV-47");
  await user.click(screen.getByRole("button", { name: "Pin goal" }));
  expect(pin).toHaveBeenCalledWith("DEV-47");
  await user.click(screen.getByRole("button", { name: "Reset goal" }));
  expect(reset).toHaveBeenCalledOnce();
  expect(submit).not.toHaveBeenCalled();
});

test("the API variants of active states work and changing assignments clears an obsolete choice", async () => {
  const user = userEvent.setup();
  const rows = tasks.map((row) => ({
    ...row,
    status: row.status.toLowerCase().replace(" ", "_"),
  }));
  const pin = vi.fn();
  const props = {
    agent: "ben",
    rows,
    current: "DEV-44",
    onPin: pin,
    onReset: vi.fn(),
  };
  const { rerender } = render(<TaskGoal {...props} />);
  await user.selectOptions(screen.getByLabelText("Task to pin"), "DEV-47");
  rerender(
    <TaskGoal {...props} rows={rows.filter((row) => row.key !== "DEV-47")} />,
  );
  await user.click(screen.getByRole("button", { name: "Pin goal" }));
  expect(pin).toHaveBeenCalledWith("DEV-44");
  rerender(<TaskGoal {...props} current="" rows={[]} />);
  expect(screen.queryByLabelText("Task to pin")).toBeNull();
  expect(screen.getByText("No current goal")).toBeTruthy();
  expect(
    (screen.getByRole("button", { name: "Pin goal" }) as HTMLButtonElement)
      .disabled,
  ).toBe(true);
});

test("pinning for the next run keeps a frozen iteration visible", () => {
  render(
    <TaskGoal
      agent="ben"
      rows={tasks}
      current="DEV-44"
      pinned="DEV-47"
      onPin={vi.fn()}
      onReset={vi.fn()}
    />,
  );
  expect(screen.getByText("Current iteration · DEV-44")).toBeTruthy();
  expect(screen.getByLabelText<HTMLSelectElement>("Task to pin").value).toBe(
    "DEV-47",
  );
});
test("long queue prefixes leave the task number visible before pinning", () => {
  const key = "ABCDEFGHIJKLMNOPQRSTUVWXYZ012345-42";
  render(
    <TaskGoal
      agent="ben"
      rows={[{ ...tasks[2], key }]}
      onPin={vi.fn()}
      onReset={vi.fn()}
    />,
  );
  expect(screen.getByRole("option").textContent?.slice(0, 18)).toContain("-42");
  expect(screen.getByText(key)).toBeTruthy();
});
