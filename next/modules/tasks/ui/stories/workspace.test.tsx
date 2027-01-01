import { afterEach, expect, test, vi } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Workspace } from "./workspace";

afterEach(cleanup);

test("only closing all descendants unlocks completion, without automatically closing the parent", async () => {
  const user = userEvent.setup();
  render(<Workspace start="detail" />);
  const status = () => screen.getByRole("combobox", { name: "Task status" });
  const blocked = () =>
    (
      within(status()).getByRole("option", {
        name: "Done",
      }) as HTMLOptionElement
    ).disabled;
  expect(blocked()).toBe(true);
  for (const key of ["DEV-43", "DEV-44"]) {
    await user.click(
      within(screen.getByRole("article")).getByRole("button", {
        name: new RegExp(key),
      }),
    );
    await user.selectOptions(status(), "Done");
    await user.click(screen.getByRole("button", { name: "Back to DEV-42" }));
  }
  expect((status() as HTMLSelectElement).value).toBe("Waiting for subtasks");
  expect(blocked()).toBe(false);
});

test("offline data is readable but edits wait for a fresh read", async () => {
  const user = userEvent.setup();
  render(<Workspace start="offline" />);
  const control = () =>
    screen.getByRole("combobox", { name: "Assignee" }) as HTMLSelectElement;
  expect(control().disabled).toBe(true);
  await user.click(screen.getByRole("button", { name: "Reconnect" }));
  expect(control().disabled).toBe(false);
});

test("the server picker opens the ledger before measuring its width", async () => {
  const user = userEvent.setup();
  const observe = vi.fn((el: Element) => expect(el).toBeInstanceOf(Element));
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe = observe;
      disconnect() {}
    },
  );
  try {
    render(<Workspace start="entry" />);
    expect(observe).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: /Studio A/ }));
    expect(observe).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("region", { name: "Task queue" })).toBeTruthy();
  } finally {
    vi.unstubAllGlobals();
  }
});

test("the queue orders equal priorities by ascending importance and leaves goals to the agent", () => {
  const { container } = render(<Workspace />);
  const items = [...container.querySelectorAll("[data-task]")];
  expect(
    items.slice(0, 2).map((item) => item.getAttribute("data-task")),
  ).toEqual(["DEV-42", "DEV-43"]);
  expect(
    items.slice(0, 2).map((item) => item.querySelector("small")?.textContent),
  ).toEqual(["1", "2"]);
  expect(
    items.slice(4, 7).map((item) => item.getAttribute("data-task")),
  ).toEqual(["DEV-46", "DEV-41", "DEV-39"]);
  expect(screen.queryByText("Agent goal")).toBeNull();
});
