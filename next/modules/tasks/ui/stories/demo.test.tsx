import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { Layout } from "./layouts";
import { tasks } from "./data";
import { TasksDemo } from "./demo";

afterEach(cleanup);

test("delegating an open subtask keeps its status and updates the branch", async () => {
  const user = userEvent.setup();
  render(<TasksDemo concept="C" />);
  await user.click(
    screen.getByRole("button", { name: /DEV-43 Test a lost start reply/ }),
  );
  await user.selectOptions(
    screen.getByRole("combobox", { name: "Assignee" }),
    "alice",
  );
  expect(screen.getByText("DEV-43 assigned to alice.")).toBeTruthy();
  expect(screen.getByRole("article").textContent).toContain("Open");
  await user.click(screen.getByRole("button", { name: /Back to DEV-42/ }));
  expect(
    screen.getByRole("button", { name: /DEV-43 Test a lost start reply/ })
      .textContent,
  ).toContain("alice");
});

test("the board opens a parent directly from an unassigned card", async () => {
  const user = userEvent.setup();
  const open = vi.fn();
  render(
    <Layout
      concept="B"
      tasks={tasks}
      open={open}
      returning={false}
      close={vi.fn()}
      detail={null}
    />,
  );
  await user.click(
    screen.getByRole("button", { name: "Parent DEV-42 for DEV-43" }),
  );
  expect(open).toHaveBeenCalledWith("DEV-42", "DEV-43");
});
