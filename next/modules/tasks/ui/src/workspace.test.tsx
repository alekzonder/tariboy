import {
  act,
  waitFor,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { DataProvider, type DataHost } from "@tariboy/ui-sdk";
import { RpcError } from "@tariboy/client";
import type { SchemaTasksItemsReplyRequest } from "@tariboy/tasks-client";
import { afterEach, test, expect, vi } from "vitest";
import { Workspace } from "./workspace";
import { pages } from "./api";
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
  const queues: { prefix: string; owners: string[]; reply_mode?: string }[] = [
    { prefix: "DEV", owners: [] },
  ];
  const call = vi
    .fn()
    .mockResolvedValueOnce({})
    .mockRejectedValueOnce(Error("offline"));
  const rpc = { watch: async () => async () => {}, call };
  const state = {
    online: true,
    revision: "a",
    stale: false,
    error: null as Error | null,
    listError: null as Error | null,
    notes: [] as ReturnType<typeof note>[],
    rows: [] as {
      key: string;
      title: string;
      queue: string;
      priority: string;
      status: string;
      version: bigint;
      waiting_for?: string[];
      reply_requests?: SchemaTasksItemsReplyRequest[];
    }[],
  };
  const host = {
    rpc: () => rpc,
    useWatches: ({ method }: { method: string }) =>
      method === "tasks.items.revision"
        ? [
            {
              data: state.error ? undefined : { revision: state.revision },
              stale: state.stale,
              error: state.error,
            },
          ]
        : [{ data: empty ? null : [{ name: "alice" }, { name: "bea" }] }],
    useRead: (
      { method }: { method: string },
      { reload }: { reload: number },
    ) => ({
      error: method.endsWith(".list") ? state.listError : null,
      data:
        method.endsWith(".list") && state.listError
          ? undefined
          : method.endsWith(".queues")
            ? queues
            : method.endsWith(".list")
              ? state.rows.map((row, i) =>
                  i === 1 && reload
                    ? { ...row, status: "waiting", version: 2n }
                    : row,
                )
              : state.notes,
    }),
  } as unknown as DataHost;
  const sidebar = document.createElement("div");
  const view = () => (
    <DataProvider value={host}>
      <Workspace
        server="Work"
        serverId="s"
        online={state.online}
        sidebar={sidebar}
        picker={null}
      />
    </DataProvider>
  );
  const { rerender } = render(view());
  return {
    state,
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
  fireEvent.click(screen.getByText("Save queue"));
  queues[0] = { prefix: "DEV", owners: ["alice"] };
  await screen.findByRole("alert");
  expect(call).toHaveBeenCalledTimes(2);
  expect(screen.queryByText("Save queue")).toBeNull();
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

test("a revision changes the second task without losing focus, selection or draft", () => {
  const { state, refresh } = setup();
  state.rows = ["DEV-1", "DEV-2"].map((key) => ({
    key,
    title: "Title " + key,
    queue: "DEV",
    priority: "P1",
    status: "open",
    version: 1n,
  }));
  refresh();
  fireEvent.click(screen.getByText("Title DEV-2"));
  const text = screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-2");
  text.focus();
  fireEvent.change(text, { target: { value: "still drafting" } });
  text.setSelectionRange(2, 7);
  state.revision = "b";
  refresh();
  expect(screen.getByLabelText<HTMLSelectElement>("Task status").value).toBe(
    "Waiting",
  );
  expect(document.activeElement).toBe(text);
  expect([text.selectionStart, text.selectionEnd, text.value]).toEqual([
    2,
    7,
    "still drafting",
  ]);
  const post = screen.getByRole<HTMLButtonElement>("button", {
    name: "Post comment",
  });
  state.online = false;
  refresh();
  expect(screen.getByText("Offline")).toBeTruthy();
  expect(text.readOnly).toBe(false);
  expect(post.disabled).toBe(true);
  state.online = true;
  state.stale = true;
  refresh();
  expect(screen.getByText("Syncing")).toBeTruthy();
  expect(post.disabled).toBe(true);
  state.stale = false;
  refresh();
  expect(screen.getByText("Live")).toBeTruthy();
  expect(post.disabled).toBe(false);
  expect(text.value).toBe("still drafting");
  state.error = Error("Access denied");
  refresh();
  expect(screen.queryByText("Title DEV-2")).toBeNull();
  expect(text.isConnected).toBe(false);
  state.online = false;
  refresh();
  expect(screen.queryByText("Title DEV-2")).toBeNull();
  state.error = null;
  state.online = true;
  refresh();
  fireEvent.click(screen.getByText("Title DEV-2"));
  expect(
    screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-2").value,
  ).toBe("");
});

test("filter exits and moves leave the draft addressed to the original task", () => {
  const { state, queues, sidebar, refresh } = setup();
  state.rows = ["DEV-1", "DEV-2"].map((key) => ({
    key,
    title: "Title " + key,
    queue: "DEV",
    priority: "P1",
    status: "open",
    version: 1n,
  }));
  refresh();
  fireEvent.click(sidebar.getByText("Open"));
  fireEvent.click(screen.getByText("Title DEV-2"));
  const text = screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-2");
  fireEvent.change(text, { target: { value: "still drafting" } });
  state.revision = "b";
  refresh();
  expect(screen.getByText(/no longer matches/)).toBeTruthy();
  expect(text.isConnected).toBe(true);
  fireEvent.click(screen.getByRole("button", { name: "Show in queue" }));
  queues.push({ prefix: "OPS", owners: [] });
  state.rows[1].queue = "OPS";
  state.revision = "c";
  refresh();
  expect(screen.getByText(/moved to OPS/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Show in queue" }));
  expect(screen.getByLabelText("Comment on DEV-2")).toBe(text);
  expect(text.value).toBe("still drafting");
});

test("a concurrent reorder between pages retains the draft through retry", async () => {
  const { state, refresh, call } = setup();
  state.rows = [
    {
      key: "DEV-1",
      title: "Investigate",
      queue: "DEV",
      priority: "P1",
      status: "open",
      version: 1n,
    },
  ];
  refresh();
  fireEvent.click(screen.getByText("Investigate"));
  const text = screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-1");
  fireEvent.change(text, { target: { value: "still drafting" } });
  await pages(
    async ({ offset }) => (offset < 2 ? ["DEV-1"] : []),
    (key) => key,
  ).catch((error) => {
    state.listError = error;
  });
  refresh();
  expect(text.isConnected).toBe(true);
  expect(
    screen.getByRole<HTMLButtonElement>("button", { name: "Post comment" })
      .disabled,
  ).toBe(true);
  state.listError = null;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(screen.getByLabelText("Comment on DEV-1")).toBe(text);
  expect(text.value).toBe("still drafting");
  expect(call).not.toHaveBeenCalled();
});

function sample(index: number) {
  return {
    key: "DEV-" + index,
    title: "Task " + index,
    queue: "DEV",
    priority: "P1",
    status: "open",
    version: 1n,
  };
}

test.each([
  [
    new RpcError(-32000, "read failed", undefined),
    new RpcError(-32003, "access denied", undefined),
  ],
  [
    new RpcError(-32010, "read failed", {
      error: { code: "tasks.internal_error" },
    }),
    new RpcError(-32010, "access denied", {
      error: { code: "tasks.forbidden" },
    }),
  ],
])(
  "a failed application read keeps both drafts until retry, denial hides them (%#)",
  (failure, denial) => {
    const { state, refresh, call } = setup();
    state.rows = [sample(1)];
    refresh();
    fireEvent.click(screen.getByText("Task 1"));
    const draft =
      screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-1");
    fireEvent.change(draft, { target: { value: "comment draft" } });
    fireEvent.click(screen.getByRole("button", { name: "New task" }));
    const field = screen.getByLabelText<HTMLInputElement>("Title");
    fireEvent.change(field, { target: { value: "new task draft" } });
    state.listError = failure;
    refresh();
    expect(field.isConnected).toBe(true);
    expect(draft.isConnected).toBe(true);
    state.listError = null;
    fireEvent.click(within(screen.getByRole("dialog")).getByText("Retry"));
    expect(field.value).toBe("new task draft");
    expect(draft.value).toBe("comment draft");
    state.listError = denial;
    refresh();
    expect(field.isConnected || draft.isConnected).toBe(false);
    expect(call).not.toHaveBeenCalled();
  },
);

test("sync blocks saving without disabling draft fields", () => {
  const { state, refresh, call } = setup();
  fireEvent.click(screen.getByRole("button", { name: "New task" }));
  const field = screen.getByLabelText<HTMLInputElement>("Title");
  field.focus();
  state.stale = true;
  refresh();
  expect(field.matches(":disabled")).toBe(false);
  expect(
    screen.getByLabelText("Description (optional)").matches(":disabled"),
  ).toBe(false);
  expect(document.activeElement).toBe(field);
  fireEvent.change(field, { target: { value: "Draft" } });
  fireEvent.submit(field.form!);
  expect(call).not.toHaveBeenCalled();
});

test("a delayed successful post cannot clear a newer draft after returning to a task", async () => {
  const { state, refresh, call } = setup();
  const posted = Promise.withResolvers<object>();
  call.mockReset().mockReturnValueOnce(posted.promise);
  state.rows = [sample(1), sample(2)];
  refresh();
  const open = (i: number) =>
    fireEvent.click(screen.getAllByText("Task " + i)[0]);
  const draft = () =>
    screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-1");
  open(1);
  fireEvent.change(draft(), { target: { value: "sent" } });
  fireEvent.click(screen.getByRole("button", { name: "Post comment" }));
  open(2);
  open(1);
  fireEvent.change(draft(), { target: { value: "new draft" } });
  await act(async () => {
    posted.resolve({});
    await posted.promise;
  });
  expect(call).toHaveBeenCalledOnce();
  expect(draft().value).toBe("new draft");
});

test("Back keeps a row beyond the first page rendered and focused", async () => {
  const { state, refresh } = setup();
  state.rows = Array.from({ length: 101 }, (_, i) => sample(i + 1));
  refresh();
  fireEvent.click(screen.getByText("Load more tasks"));
  const row = screen.getByText("Task 101").closest("button");
  fireEvent.click(row!);
  fireEvent.click(screen.getByText("Back to queue"));
  expect(row?.isConnected).toBe(true);
  await waitFor(() => expect(document.activeElement === row).toBe(true));
});

test("opening a task never steals focus back from a fast typist", () => {
  const { state, refresh } = setup();
  state.rows = [sample(1)];
  refresh();
  let focus: FrameRequestCallback | undefined;
  vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
    focus = callback;
    return 1;
  });
  fireEvent.click(screen.getByText("Task 1"));
  const draft = screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-1");
  draft.focus();
  fireEvent.change(draft, { target: { value: "typing" } });
  focus!(0);
  expect(document.activeElement === draft).toBe(true);
});

function note(id: bigint) {
  return {
    id,
    author: "bea",
    created: "2027-01-01T10:00:00Z",
    text: "Check " + id,
  };
}

test("a comment on a moved selection never labels an unrelated queue update", () => {
  const { state, queues, refresh } = setup();
  state.rows = [sample(1), sample(2)];
  queues.push({ prefix: "OPS", owners: [] });
  refresh();
  fireEvent.click(screen.getByText("Task 2"));
  state.rows = [
    { ...sample(1), version: 2n },
    { ...sample(2), queue: "OPS" },
  ];
  state.notes = [note(1n)];
  state.revision = "b";
  refresh();
  expect(screen.queryByText("bea commented")).toBeNull();
  expect(screen.getByText("DEV-1 updated.")).toBeTruthy();
});

test("successive comments with identical wording each update the same live region once", () => {
  const { state, refresh } = setup();
  state.rows = [sample(1)];
  refresh();
  fireEvent.click(screen.getByText("Task 1"));
  state.notes = [note(1n)];
  state.revision = "b";
  refresh();
  const status = screen
    .getByText("DEV-1 has a new comment.")
    .closest('[role="status"]')!;
  const first = status.firstChild;
  state.notes = [...state.notes, note(2n)];
  state.revision = "c";
  refresh();
  expect(status.isConnected).toBe(true);
  expect(status.textContent).toBe("DEV-1 has a new comment.");
  expect(status.firstChild).not.toBe(first);
  const second = status.firstChild;
  refresh();
  expect(status.firstChild).toBe(second);
});

test("Waiting for combines with status and distinguishes customer from the agent", () => {
  const { state, refresh } = setup();
  state.rows = [
    { ...sample(1), status: "waiting", waiting_for: ["alice", "customer"] },
    { ...sample(2), status: "waiting", waiting_for: ["agent:customer"] },
    { ...sample(3), waiting_for: ["customer"] },
  ];
  refresh();
  fireEvent.click(screen.getByText("Filters"));
  fireEvent.change(screen.getByLabelText("Waiting for"), {
    target: { value: "customer" },
  });
  fireEvent.change(screen.getByLabelText("Status"), {
    target: { value: "Waiting" },
  });
  fireEvent.click(screen.getByText("Apply filters"));
  expect(
    screen.getByText("Waiting for @alice, @customer").closest("button")?.dataset
      .task,
  ).toBe("DEV-1");
  expect(screen.queryByText("Task 2")).toBeNull();
  expect(screen.queryByText("Task 3")).toBeNull();
});

test("source focuses the requested comment and stale dismissal preserves the draft and new request", async () => {
  const { state, refresh, call } = setup();
  const request = {
    recipient: "agent:customer",
    created: note(2n).created,
    comment_id: 2n,
  };
  state.rows = [
    {
      ...sample(1),
      waiting_for: [request.recipient],
      reply_requests: [request],
    },
  ];
  state.notes = [note(1n), note(2n), note(3n)];
  refresh();
  fireEvent.click(screen.getByText("Task 1"));
  fireEvent.click(screen.getByRole("link", { name: /#2/ }));
  expect(document.activeElement?.textContent).toContain("Check 2");
  const draft = screen.getByLabelText<HTMLTextAreaElement>("Comment on DEV-1");
  fireEvent.change(draft, { target: { value: "still drafting" } });
  const dismiss = screen.getByRole<HTMLButtonElement>("button", {
    name: "Dismiss request for agent:customer",
  });
  state.stale = true;
  refresh();
  expect(dismiss.disabled).toBe(true);
  state.stale = false;
  refresh();
  call.mockReset().mockImplementationOnce(async () => {
    state.rows[0] = {
      ...state.rows[0],
      version: 3n,
      reply_requests: [{ ...request, comment_id: 3n }],
    };
    throw new RpcError(-32010, "Task version conflict.", {
      error: { code: "tasks.conflict" },
    });
  });
  fireEvent.click(dismiss);
  await screen.findByText(/Review the latest requests/);
  expect(call).toHaveBeenCalledOnce();
  expect(call.mock.calls[0][0]).toBe("tasks.items.dismiss");
  expect(call.mock.calls[0][1]).toEqual({
    key: "DEV-1",
    version: 1n,
    waiting_for: "agent:customer",
  });
  expect(screen.getByRole("link", { name: /#3/ })).toBeTruthy();
  expect(screen.getByLabelText("Comment on DEV-1")).toBe(draft);
  expect(draft.value).toBe("still drafting");
});

test("saving reply automation preserves existing owners", async () => {
  const { queues, sidebar, call, refresh } = setup();
  queues[0] = { prefix: "DEV", owners: ["alice"], reply_mode: "manual" };
  refresh();
  fireEvent.click(sidebar.getByText("Manage queues"));
  const mode = screen.getByLabelText<HTMLSelectElement>("Reply automation");
  expect(mode.value).toBe("manual");
  fireEvent.change(mode, { target: { value: "automatic" } });
  fireEvent.click(screen.getByText("Save queue"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(call).toHaveBeenCalledOnce();
  expect(call.mock.calls[0].slice(0, 2)).toEqual([
    "tasks.items.queue-mode",
    { queue: "DEV", reply_mode: "automatic" },
  ]);
});

test("a revision changing reply automation blocks saving a stale queue panel", async () => {
  const { queues, sidebar, call, state, refresh } = setup();
  queues[0].reply_mode = "semi";
  refresh();
  fireEvent.click(sidebar.getByText("Manage queues"));
  fireEvent.change(screen.getByLabelText("Reply automation"), {
    target: { value: "automatic" },
  });
  queues[0].reply_mode = "manual";
  state.revision = "b";
  refresh();
  fireEvent.click(screen.getByText("Save queue"));
  await screen.findByText(/Reply automation changed/);
  expect(call).not.toHaveBeenCalled();
});
