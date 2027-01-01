import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { DataProvider, type DataHost } from "@tariboy/ui-sdk";
import { afterEach, test, expect, vi } from "vitest";
import { Workspace } from "./workspace";
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
function setup(empty = false) {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  const queues = [{ prefix: "DEV", owners: [] as string[] }];
  const call = vi
    .fn()
    .mockResolvedValueOnce({})
    .mockRejectedValueOnce(Error("offline"));
  const rpc = { watch: async () => async () => {}, call };
  const host = {
    rpc: () => rpc,
    useWatches: () => [
      { data: empty ? null : [{ name: "alice" }, { name: "bea" }] },
    ],
    useRead: ({ method }: { method: string }) => ({
      data: method.endsWith(".queues") ? queues : [],
    }),
  } as unknown as DataHost;
  const sidebar = document.createElement("div");
  const view = () => (
    <DataProvider value={host}>
      <Workspace
        server="Work"
        serverId="s"
        online
        sidebar={sidebar}
        picker={null}
      />
    </DataProvider>
  );
  const { rerender } = render(view());
  return {
    queues,
    call,
    sidebar: within(sidebar),
    refresh: () => rerender(view()),
  };
}
test("a new alphabetically earlier queue cannot redirect a task draft", () => {
  const { refresh, queues } = setup();
  fireEvent.click(screen.getByRole("button", { name: "New task" }));
  queues.unshift({ prefix: "AAA", owners: [] });
  refresh();
  expect(screen.getByText(/New task in DEV/)).toBeTruthy();
});
test("a partial grant failure requires reviewing fresh data before trying again", async () => {
  const { queues, call, sidebar } = setup();
  fireEvent.click(sidebar.getByText("Manage queues"));
  for (const input of screen.getAllByRole("checkbox")) fireEvent.click(input);
  fireEvent.click(screen.getByText("Save owners"));
  queues[0] = { prefix: "DEV", owners: ["alice"] };
  await screen.findByRole("alert");
  expect(call).toHaveBeenCalledTimes(2);
  expect(screen.queryByText("Save owners")).toBeNull();
  fireEvent.click(sidebar.getByText("Manage queues"));
  expect(
    screen.getByRole<HTMLInputElement>("checkbox", { name: "alice" }).checked,
  ).toBe(true);
});
test("an unconfirmed submission reuses a request ID until the draft changes", async () => {
  const { call } = setup();
  call.mockReset().mockRejectedValue(Error("offline"));
  fireEvent.click(screen.getByRole("button", { name: "New task" }));
  const field = screen.getByLabelText("Title");
  for (const [i, title] of ["Start", "Start", "Different"].entries()) {
    fireEvent.change(field, { target: { value: title } });
    fireEvent.click(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "Create task",
      }),
    );
    await screen.findByText(/Change not confirmed/);
    expect(call).toHaveBeenCalledTimes(i + 1);
  }
  const ids = call.mock.calls.map((c) => c[1].request_id);
  expect(ids[0]).toBeTruthy();
  expect(ids[0]).toBe(ids[1]);
  expect(ids[2]).not.toBe(ids[1]);
});
test("an empty agent directory still allows unassigned tasks", () => {
  setup(true);
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "New task" })
      .disabled,
  ).toBe(false);
});
