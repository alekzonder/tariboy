import { core } from "./preferences";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { createCoreClient } from "@tariboy/core-client";
import { useServers } from "@tariboy/ui-sdk";
import { threads } from "../features/threads";
import { operations } from "../features/operations";
import { useDraft } from "../features/threads/delivery";
import { createRegistry } from "../runtime/registry";
import { Provider } from "../runtime/provider";
import { createWorkspaces } from "../runtime/workspaces";
import { createScenario } from "../playground/scenarios";
import { Workbench } from "./shell";

beforeEach(() => {
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
});
afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
  localStorage.clear();
  vi.unstubAllGlobals();
});
const resource = { serverId: "B", type: "core.thread", id: "1" };
const item = { id: "permission", title: "Review changes", resource };
const click = (name: string | RegExp) =>
  fireEvent.click(screen.getByRole("button", { name }));
function setup() {
  const runtime = createRegistry();
  runtime.register(threads);
  const scenario = createScenario("permission-request");
  const model = createWorkspaces(scenario);
  render(
    <Provider runtime={runtime} workspaces={model}>
      <Workbench />
    </Provider>,
  );
  return { runtime, model, scenario };
}

test("focusAndStaleResults", async () => {
  const { runtime, model } = setup();
  let signal!: AbortSignal;
  const late = Promise.withResolvers<(typeof item)[]>();
  act(() => {
    runtime.register({
      id: "demo",
      activate({ search }) {
        search.register({
          id: "slow",
          title: "Slow",
          search: (_q, options) => {
            signal = options.signal;
            return late.promise;
          },
        });
        search.register({
          id: "broken",
          title: "Archive",
          search() {
            throw Error("private");
          },
        });
      },
    });
  });
  await screen.findByLabelText("Filter threads");
  const trigger = screen.getByLabelText("Command palette");
  trigger.focus();
  fireEvent.keyDown(trigger, { key: "k", ctrlKey: true });
  const input = screen.getByLabelText("Search commands and resources");
  fireEvent.change(input, { target: { value: "Review" } });
  await screen.findByText("Archive search unavailable.");
  expect(screen.queryByText("private")).toBeNull();
  await screen.findByRole("button", {
    name: "Review release notes · Studio B",
  });
  const previous = signal;
  fireEvent.change(input, { target: { value: "Revi" } });
  expect(previous.aborted).toBe(true);
  fireEvent.keyDown(input, { key: "Escape" });
  expect(document.activeElement).toBe(trigger);
  fireEvent.keyDown(trigger, { key: "k", metaKey: true });
  fireEvent.change(screen.getByLabelText("Search commands and resources"), {
    target: { value: "Review" },
  });
  let id = "";
  act(() => {
    id = model.addGroup("Other");
  });
  fireEvent.change(screen.getByLabelText("Workspace"), {
    target: { value: id },
  });
  expect(signal.aborted).toBe(true);
  await act(async () => late.resolve([item]));
  expect(screen.queryByRole("dialog")).toBeNull();
  click("Command palette");
  expect(screen.queryByText(/Review/)).toBeNull();
});

test("disposes attention, commands and pending search together", async () => {
  const { runtime } = setup();
  const execute = vi.fn();
  const slow = Promise.withResolvers<(typeof item)[]>();
  let dispose!: () => void;
  act(() => {
    dispose = runtime.register({
      id: "demo",
      activate({ commands, attention, search, notifications }) {
        commands.register({
          id: "start",
          title: "Start demo",
          execute() {
            execute();
            notifications.toast({ type: "success", message: "Demo started" });
          },
          when: (ctx) => ctx.screen === "core.threads",
        });
        search.register({
          id: "demo",
          title: "Demo",
          search: () => slow.promise,
        });
        attention.register({ id: "actions", source: () => [item] });
      },
    });
  });
  click("Attention center (1)");
  click("Review changes · Studio B");
  expect(location.pathname).toBe("/w/default/s/B/threads/1");
  click("Command palette");
  expect(screen.queryByText("Start demo")).toBeNull();
  expect(screen.getByText("Recent")).toBeTruthy();
  click("Threads");
  click("Command palette");
  click("Start demo");
  expect(execute).toHaveBeenCalledOnce();
  expect(screen.getByText("Demo started")).toBeTruthy();
  click("Command palette");
  fireEvent.change(screen.getByLabelText("Search commands and resources"), {
    target: { value: "demo" },
  });
  act(() => dispose());
  await act(async () => slow.resolve([item]));
  expect(screen.queryByText("Demo started")).toBeNull();
  expect(screen.queryByText("Start demo")).toBeNull();
  expect(screen.queryByText(/Review changes/)).toBeNull();
  expect(screen.getByLabelText("Attention center (0)")).toBeTruthy();
});

test("live permission count clears on external cancellation without moving focus", async () => {
  const { scenario } = setup();
  const thread = createCoreClient(scenario.client("B")).core.thread;
  const input = await screen.findByLabelText("Filter threads");
  input.focus();
  await thread.send({ id: "1", text: "wait" });
  await screen.findByLabelText("Attention center (1)");
  expect(document.activeElement).toBe(input);
  click("Attention center (1)");
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByRole("button", { name: /Studio B/ })).toBeTruthy();
  const { run_id, request_id } = await thread.get({ id: "1" });
  await thread.cancel({ id: "1", run_id, request_id });
  await dialog.findByText("Nothing needs your attention.");
  await waitFor(() =>
    expect(screen.getByLabelText("Attention center (0)")).toBeTruthy(),
  );
});

test("uses a known workspace for a resource, never connects an unknown server", async () => {
  const { model, runtime } = setup();
  await screen.findByLabelText("Filter threads");
  const network = vi.fn();
  vi.stubGlobal("fetch", network);
  vi.stubGlobal("WebSocket", network);
  let id = "";
  act(() => {
    id = model.addGroup("Other");
    model.include(id, "B", true);
    model.include("default", "B", false);
    runtime.register({
      id: "issues",
      activate({ attention }) {
        attention.register({
          id: "open",
          source: () => [
            item,
            { ...item, resource: { ...resource, serverId: "missing" } },
          ],
        });
      },
    });
  });
  click("Attention center (2)");
  click("Review changes · missing");
  expect(screen.getByText("Unknown server")).toBeTruthy();
  click("Review changes · Studio B");
  click("Other");
  expect(location.pathname).toBe("/w/" + id + "/s/B/threads/1");
  expect(network).not.toHaveBeenCalled();
});

test("restores widths on device and widget order, visibility and collapsing per workspace", async () => {
  const runtime = createRegistry();
  runtime.register(threads);
  runtime.register({
    id: "review",
    activate({ slots }) {
      for (const id of ["A", "B"])
        slots.register("context.sections", {
          id,
          title: id,
          component: () => <p>{id}</p>,
        });
    },
  });
  localStorage.setItem(
    "tariboy.workspaces",
    JSON.stringify({
      groups: [
        { id: "default", name: "Default", serverIds: [] },
        { id: "other", name: "Other", serverIds: [] },
      ],
      servers: [],
    }),
  );
  const mount = () =>
    render(
      <Provider runtime={runtime}>
        <Workbench />
      </Provider>,
    );
  const first = mount();
  const change = (name: string, value: string) =>
    fireEvent.change(screen.getByLabelText(name), { target: { value } });
  await screen.findByLabelText("Layout settings");
  click("Layout settings");
  fireEvent.keyDown(screen.getByLabelText("Resize sidebar"), {
    key: "ArrowRight",
  });
  click("Move B up");
  change("A visibility", "Collapsed");
  click("Close");
  const inspector = () => screen.getByLabelText("Inspector", { exact: true });
  expect(inspector().textContent).toBe("BA");
  expect(within(inspector()).getByRole("button", { name: "A" })).toBeTruthy();
  click("Layout settings");
  change("A visibility", "Hidden");
  change("B visibility", "Hidden");
  click("Close");
  expect(screen.queryByLabelText("Toggle inspector")).toBeNull();
  change("Workspace", "other");
  expect(inspector().textContent).toBe("AB");
  click("Toggle inspector");
  change("Workspace", "default");
  first.unmount();
  mount();
  await screen.findByLabelText("Layout settings");
  expect(screen.queryByLabelText("Toggle inspector")).toBeNull();
  click("Layout settings");
  expect(
    screen.getByLabelText("Resize sidebar").getAttribute("aria-valuenow"),
  ).toBe("256");
  change("B visibility", "Visible");
  change("A visibility", "Visible");
  click("Close");
  expect(inspector().textContent).toBe("BA");
  change("Workspace", "other");
  expect(
    screen.getByLabelText("Toggle inspector").getAttribute("aria-expanded"),
  ).toBe("false");
});

test("a copied resource address offers a workspace when the original is gone", async () => {
  history.replaceState(null, "", "/w/other/s/B/threads/1");
  setup();
  const link = screen.getByRole("link", { name: "Open in Default" });
  expect(link.getAttribute("href")).toBe("/w/default/s/B/threads/1");
  fireEvent.click(link);
  await screen.findByLabelText("Message");
});

test("sidebar distinguishes an unseen update until the thread opens", async () => {
  const { scenario } = setup();
  await screen.findByLabelText("Filter threads");
  const thread = createCoreClient(scenario.client("B")).core.thread;
  await thread.send({ id: "1", text: "wait" });
  await screen.findByLabelText("Attention center (1)");
  const { run_id, request_id } = await thread.get({ id: "1" });
  await thread.cancel({ id: "1", run_id, request_id });
  const sidebar = within(screen.getByLabelText("Sidebar", { exact: true }));
  const link = await sidebar.findByRole("link", { name: /Studio B.*Updated/ });
  fireEvent.click(link);
  await screen.findByLabelText("Message");
  expect(sidebar.queryByRole("link", { name: /Updated/ })).toBeNull();
});

test("server API availability gates the same toolbar and palette commands", async () => {
  const { model, runtime } = setup();
  await screen.findByLabelText("Filter threads");
  const action = vi.fn();
  act(() => {
    runtime.register({
      id: "review",
      activate({ commands, slots }) {
        const when = ({
          apiAvailable,
        }: import("@tariboy/ui-sdk").WorkspaceContext) =>
          !!apiAvailable?.({ api: "core", version: "1.0.0", serverId: "B" });
        commands.register({
          id: "check",
          title: "Check changes",
          when,
          icon: () => null,
          execute: action,
        });
        slots.register("context.sections", {
          id: "check",
          when,
          component: () => <p>Changes</p>,
        });
      },
    });
  });
  click("Check changes");
  click("Command palette");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "Check changes",
    }),
  );
  expect(action).toHaveBeenCalledTimes(2);
  expect(screen.getByText("Changes")).toBeTruthy();
  await act(async () => model.disconnect("B"));
  click("Command palette");
  expect(screen.queryByText("Changes")).toBeNull();
  expect(screen.queryByRole("button", { name: "Check changes" })).toBeNull();
});

test.each(["escape", "workspace", "dispose", "profile", "superseded"])(
  "delayed command cannot affect a later dialog or context after %s",
  async (change) => {
    const { runtime, model } = setup();
    await screen.findByLabelText("Filter threads");
    let remove!: () => void;
    const pending = Promise.withResolvers<void>();
    const toolbar = change === "profile";
    act(() => {
      runtime.register({
        id: "review",
        activate({ commands, notifications }) {
          remove = commands.register({
            id: "late",
            title: "Publish",
            icon: () => null,
            async execute() {
              await pending.promise;
              notifications.toast({ type: "success", message: "Late result" });
              if (toolbar) throw new Error("private");
            },
          });
          commands.register({
            id: "second",
            title: "Check again",
            async execute() {
              throw new Error("rejected");
            },
          });
        },
      });
    });
    if (toolbar) click("Publish");
    else {
      click("Command palette");
      fireEvent.click(within(screen.getByRole("dialog")).getByText("Publish"));
    }
    if (change === "escape") {
      fireEvent.keyDown(
        screen.getByLabelText("Search commands and resources"),
        { key: "Escape" },
      );
      click("Command palette");
    } else if (change === "workspace") {
      let id = "";
      act(() => {
        id = model.addGroup("Other");
      });
      fireEvent.change(screen.getByLabelText("Workspace"), {
        target: { value: id },
      });
      click("Command palette");
    } else if (change === "dispose") {
      act(() => remove());
    } else if (change === "superseded") {
      click("Check again");
      await screen.findByText(/Check again failed/);
    } else await act(async () => model.disconnect("B"));
    await act(async () => pending.resolve());
    if (!toolbar)
      expect(
        screen.queryByRole("dialog", { name: "Command palette" }),
      ).toBeTruthy();
    expect(screen.queryByText("Late result")).toBeNull();
    expect(screen.queryByText(/Publish failed/)).toBeNull();
  },
);

test("workspace recovery preserves multi-parameter routes and skips ambiguous recents", () => {
  history.replaceState(
    null,
    "",
    "/w/gone/s/B/m/review/projects/Project%20A/items/1",
  );
  const { runtime, model } = setup();
  act(() => {
    runtime.register({
      id: "review",
      activate({ screens }) {
        screens.register({
          id: "issue",
          scope: "server",
          path: "projects/:project/items/:id",
          component: () => "Issue",
        });
      },
    });
  });
  const link = screen.getByRole("link", { name: "Open in Default" });
  expect(link.getAttribute("href")).toBe(
    "/w/default/s/B/m/review/projects/Project%20A/items/1",
  );
  fireEvent.click(link);
  expect(screen.getByText("Issue")).toBeTruthy();
  expect(model.recent.get("default") ?? []).toEqual([]);
});

test("resolving an earlier request keeps keyboard focus, even for matching IDs in another source", () => {
  const { runtime } = setup();
  let remove!: () => void;
  act(() => {
    runtime.register({
      id: "review",
      activate({ attention }) {
        remove = attention.register({ id: "first", source: () => [item] });
        attention.register({
          id: "second",
          source: () => [{ ...item, title: "Keep this request" }],
        });
      },
    });
  });
  click("Attention center (2)");
  const keep = screen.getByRole("button", { name: /Keep this request/ });
  keep.focus();
  act(() => remove());
  expect(document.activeElement).toBe(keep);
});

test("reordering Inspector sections preserves a temporarily unavailable API's position", async () => {
  const { runtime, model } = setup();
  await screen.findByLabelText("Filter threads");
  act(() => {
    runtime.register({
      id: "review",
      activate({ slots }) {
        for (const id of ["A", "B", "C"])
          slots.register("context.sections", {
            id,
            title: id,
            component: () => id,
            when: (ctx) =>
              id !== "A" ||
              !!ctx.apiAvailable?.({
                api: "core",
                version: "1.0.0",
                serverId: "B",
              }),
          });
      },
    });
  });
  const order = () =>
    screen.getByLabelText("Inspector", { exact: true }).textContent;
  click("Layout settings");
  click("Move B up");
  click("Close");
  expect(order()).toBe("BAC");
  const states = model.connections.states;
  const previous = states.getState().B;
  act(() => states.setState({ B: { ...previous, apis: {} } }));
  expect(order()).toBe("BC");
  click("Layout settings");
  click("Move C up");
  click("Close");
  expect(order()).toBe("CB");
  act(() => states.setState({ B: previous }));
  expect(order()).toBe("CAB");
});

test.each([true, false])(
  "reads belong to the open thread, mobile = %s",
  async (mobile) => {
    if (mobile)
      vi.stubGlobal("matchMedia", () => ({
        matches: true,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      }));
    const { runtime, scenario } = setup();
    await screen.findByLabelText("Filter threads");
    const thread = createCoreClient(scenario.client("B")).core.thread;
    await thread.send({ id: "1", text: "wait" });
    await screen.findByLabelText("Attention center (1)");
    const { run_id, request_id } = await thread.get({ id: "1" });
    await thread.cancel({ id: "1", run_id, request_id });
    await screen.findByLabelText("Attention center (0)");
    if (mobile) click("Toggle sidebar");
    const updated = await screen.findByRole("link", {
      name: /Studio B.*Updated/,
    });
    if (!mobile) {
      act(() => {
        runtime.register({
          id: "tasks",
          activate({ screens }) {
            screens.register({
              id: "task",
              scope: "server",
              path: "tasks/:id",
              component: () => "Task",
            });
          },
        });
      });
      history.pushState(null, "", "/w/default/s/B/m/tasks/tasks/1");
      act(() => window.dispatchEvent(new PopStateEvent("popstate")));
      expect(screen.getByText("Task")).toBeTruthy();
      expect(updated.getAttribute("aria-current")).toBeNull();
      expect(updated.textContent).toContain("Updated");
    }
    fireEvent.click(updated);
    await screen.findByLabelText("Message");
    if (mobile) history.back();
    else fireEvent.click(screen.getByRole("link", { name: "Threads" }));
    await screen.findByLabelText("Filter threads");
    if (mobile) click("Toggle sidebar");
    expect(screen.queryByRole("link", { name: /Updated/ })).toBeNull();
  },
);

test("only the latest invocation can navigate or publish asynchronous feedback", async () => {
  const { runtime } = setup();
  const first = Promise.withResolvers<void>();
  const second = Promise.withResolvers<void>();
  act(() => {
    runtime.register({
      id: "review",
      activate({ commands }) {
        let attempt = 0;
        commands.register({
          id: "copy",
          title: "Copy review",
          icon: () => null,
          async execute(_, navigation, notifications) {
            const n = ++attempt;
            await (n === 1 ? first : second).promise;
            notifications.toast({ type: "success", message: "Copied " + n });
            if (n === 1) navigation.open("core.newThread");
          },
        });
      },
    });
  });
  click("Copy review");
  click("Copy review");
  await act(async () => second.resolve());
  expect(screen.getByText("Copied 2")).toBeTruthy();
  await act(async () => first.resolve());
  expect(screen.queryByText("Copied 1")).toBeNull();
  expect(location.pathname).toBe("/w/default/threads");
});

test("the rename command rolls back after a failed write and preserves the edit", async () => {
  const { scenario } = setup();
  await screen.findByLabelText("Filter threads");
  const canvas = within(document.querySelector(".canvas")!);
  fireEvent.click(canvas.getByRole("link", { name: /Studio B/ }));
  await screen.findByLabelText("Message");
  click("Command palette");
  click("Rename thread");
  const title = await screen.findByLabelText("Title");
  fireEvent.change(title, { target: { value: "New title" } });
  const reply = Promise.withResolvers<never>();
  const call = vi
    .spyOn(scenario.client("B"), "call")
    .mockReturnValueOnce(reply.promise);
  click("Rename thread");
  await canvas.findByText("New title");
  expect(call.mock.calls[0].slice(0, 2)).toEqual([
    "core.thread.update",
    { title: "New title", id: "1" },
  ]);
  await act(async () => reply.reject(new Error("Cannot rename thread")));
  await canvas.findByText("Cannot rename thread");
  expect(canvas.getByText("Review release notes")).toBeTruthy();
  expect(canvas.getByDisplayValue("New title")).toBeTruthy();
  expect(call).toHaveBeenCalledOnce();
});

test("deletion clears the target draft only after the receipt, even when the list updates first", async () => {
  const runtime = createRegistry();
  runtime.register(threads);
  const scenario = createScenario("multiple-servers");
  const model = createWorkspaces(scenario);
  function Draft() {
    const [text] = useDraft("B", "1");
    return <output aria-label="Current draft">{text}</output>;
  }
  render(
    <Provider runtime={runtime} workspaces={model}>
      <Workbench />
      <Draft />
    </Provider>,
  );
  await screen.findByLabelText("Filter threads");
  const canvas = within(document.querySelector(".canvas")!);
  fireEvent.click(canvas.getByRole("link", { name: /Studio B/ }));
  fireEvent.change(await screen.findByLabelText("Message"), {
    target: { value: "Private draft" },
  });
  fireEvent.click(screen.getByRole("link", { name: "Delete thread" }));
  const client = scenario.client("B");
  const reply = Promise.withResolvers<void>();
  const original = client.call.bind(client);
  vi.spyOn(client, "call").mockImplementationOnce(
    async (method, params, version) => {
      const result = await original(method, params, version);
      await reply.promise;
      return result;
    },
  );
  click("Confirm deletion");
  await canvas.findByText("Working…", { selector: 'p[role="status"]' });
  expect(screen.getByLabelText("Current draft").textContent).toBe(
    "Private draft",
  );
  await act(async () => reply.resolve());
  await screen.findByLabelText("Filter threads");
  expect(screen.getByLabelText("Current draft").textContent).toBe("");
});

async function openThreadB() {
  const { scenario } = setup();
  await screen.findByLabelText("Filter threads");
  const canvas = within(document.querySelector(".canvas")!);
  fireEvent.click(canvas.getByRole("link", { name: /Studio B/ }));
  await screen.findByLabelText("Message");
  return scenario.client("B");
}

test("a delayed response receipt blocks a second permission after the list briefly empties", async () => {
  const client = await openThreadB();
  const thread = createCoreClient(client).core.thread;
  await thread.send({ id: "1", text: "First" });
  await screen.findByRole("button", { name: "Deny once" });
  const ack = Promise.withResolvers<void>();
  const original = client.call.bind(client);
  const call = vi
    .spyOn(client, "call")
    .mockImplementationOnce(async (method, params, version) => {
      const result = await original(method, params, version);
      await ack.promise;
      return result;
    });
  click("Deny once");
  await waitFor(() =>
    expect(screen.queryByText("Waiting for permission")).toBeNull(),
  );
  await thread.send({ id: "1", text: "Next" });
  const second = await screen.findByRole("button", { name: "Deny once" });
  expect(second.hasAttribute("disabled")).toBe(true);
  fireEvent.click(second);
  expect(
    call.mock.calls.filter(([method]) => method === "core.thread.respond"),
  ).toHaveLength(1);
  await act(async () => ack.resolve());
  await waitFor(() => expect(second.hasAttribute("disabled")).toBe(false));
});

test.each(["rename", "directory"])(
  "dirty settings survive %s while untouched fields follow the watch",
  async (change) => {
    const client = await openThreadB();
    fireEvent.click(screen.getByRole("link", { name: "Thread settings" }));
    const edit = (label: string, value: string) =>
      fireEvent.change(screen.getByLabelText(label), { target: { value } });
    await screen.findByRole("option", { name: "Ask for approval" });
    edit("Model", "custom");
    edit("Effort", "high");
    if (change === "rename") {
      await createCoreClient(client).core.thread.update({
        id: "1",
        title: "External rename",
        permission_mode: "read-only",
      });
      await within(document.querySelector(".canvas")!).findByText(
        "External rename",
      );
    } else {
      const cwd = screen.getByLabelText<HTMLInputElement>("Directory").value;
      edit("Directory", "");
      edit("Directory", cwd);
    }
    await screen.findByRole("option", { name: "Ask for approval" });
    expect(screen.getByLabelText<HTMLInputElement>("Model").value).toBe(
      "custom",
    );
    expect(screen.getByLabelText<HTMLInputElement>("Effort").value).toBe(
      "high",
    );
    if (change === "rename")
      expect(
        screen.getByLabelText<HTMLSelectElement>("Permissions").value,
      ).toBe("read-only");
    await waitFor(() =>
      expect(
        screen
          .getByRole("button", { name: "Save settings" })
          .hasAttribute("disabled"),
      ).toBe(false),
    );
    const call = vi.spyOn(client, "call");
    click("Save settings");
    await screen.findByLabelText("Message");
    expect(
      call.mock.calls.find(([method]) => method === "core.thread.update")?.[1],
    ).toEqual({ id: "1", model: "custom", effort: "high" });
  },
);

test.each(["short log page", "stalled log"])(
  "an operation handles a %s using the exact cursor",
  async (kind) => {
    const { runtime, scenario } = setup();
    act(() => {
      runtime.register(operations);
    });
    fireEvent.click(await screen.findByRole("link", { name: "Operations" }));
    const entry = await screen.findByRole("button", { name: /Build release/ });
    const client = scenario.client("A");
    const log = await createCoreClient(client).daemon.operation.logs({
      id: BigInt("9007199254740993"),
    });
    const first = {
      ...log![0],
      seq: log![0].seq - BigInt(1),
      message: "First page",
    };
    const call = vi.spyOn(client, "call").mockResolvedValueOnce([first]);
    if (kind === "stalled log") call.mockResolvedValueOnce([first]);
    fireEvent.click(entry);
    await screen.findByText(/First page/);
    if (kind === "short log page") await screen.findByText(/Files checked/);
    expect(call).toHaveBeenCalledTimes(2);
    expect(call.mock.calls[1][1]).toMatchObject({ after: first.seq });
    expect(screen.getAllByText(/First page/)).toHaveLength(1);
  },
);

test("isolates toolbar icons and scopes their SDK hooks to compatible servers", async () => {
  const { runtime, model } = setup();
  const states = model.connections.states;
  const errors = vi.spyOn(console, "error").mockImplementation(() => {});
  try {
    act(() => {
      const a = states.getState().A;
      states.setState({ A: { ...a, apis: { ...a.apis, demo: "1.0.0" } } });
      runtime.register(
        {
          id: "demo",
          activate({ commands }) {
            commands.register({
              id: "restricted",
              title: "Restricted",
              icon: () => (
                <span>
                  Targets{" "}
                  {useServers()
                    .map((s) => s.id)
                    .join()}
                </span>
              ),
              execute: vi.fn(),
            });
            commands.register({
              id: "broken",
              title: "Broken",
              icon: () => {
                throw new Error("private");
              },
              execute: vi.fn(),
            });
          },
        },
        { required: { demo: "1.0.0" }, optional: {} },
      );
    });
    expect(screen.getByText("Targets A")).toBeTruthy();
    expect(screen.getByText("This component is unavailable.")).toBeTruthy();
    await screen.findByLabelText("Filter threads");
  } finally {
    errors.mockRestore();
  }
});

test("disconnected module screens show reconnection guidance and withhold actions until recovery", () => {
  history.replaceState(null, "", "/w/default/m/demo/main");
  const { runtime, model } = setup();
  const states = model.connections.states;
  const a = states.getState().A;
  const connected = { ...a, apis: { ...a.apis, demo: "1.0.0" } };
  act(() => {
    states.setState({ A: connected });
    runtime.register(
      {
        id: "demo",
        activate({ screens, commands }) {
          screens.register({
            id: "main",
            scope: "workspace",
            path: "main",
            component: () => <p>Demo data</p>,
          });
          commands.register({
            id: "run",
            title: "Run demo",
            icon: () => null,
            execute: vi.fn(),
          });
        },
      },
      { required: { demo: "1.0.0" }, optional: {} },
    );
  });
  expect(screen.getByText("Demo data")).toBeTruthy();
  expect(screen.getByLabelText("Run demo")).toBeTruthy();
  act(() => states.setState({ A: { status: "offline", apis: {} } }));
  expect(screen.getByText(/Reconnect a compatible server/)).toBeTruthy();
  expect(screen.queryByText("Demo data")).toBeNull();
  expect(screen.queryByLabelText("Run demo")).toBeNull();
  act(() => states.setState({ A: connected }));
  expect(screen.getByText("Demo data")).toBeTruthy();
  expect(screen.getByLabelText("Run demo")).toBeTruthy();
});

test("the app searches beyond the first page without a full-list subscription", async () => {
  const runtime = createRegistry();
  runtime.register(core);
  const scenario = createScenario("hundred-threads");
  const subscriptions = scenario.servers.map(({ id }) =>
    vi.spyOn(scenario.client(id), "watch"),
  );
  const model = createWorkspaces(scenario);
  render(
    <Provider runtime={runtime} workspaces={model}>
      <Workbench studio={{}} />
    </Provider>,
  );
  const rail = await screen.findByRole("navigation", {
    name: "Recent threads",
  });
  await waitFor(() =>
    expect(within(rail).getAllByRole("link")).toHaveLength(20),
  );
  click(/^Search/);
  const dialog = await screen.findByRole("dialog");
  fireEvent.change(within(dialog).getByRole("searchbox"), {
    target: { value: "Checklist 50" },
  });
  await waitFor(() =>
    expect(
      within(dialog).getAllByRole("button", { name: /Checklist 50/ }),
    ).toHaveLength(2),
  );
  fireEvent.click(
    within(dialog).getAllByRole("button", { name: /Checklist 50/ })[0],
  );
  await screen.findByText("5 / 5");
  await screen.findByLabelText("Message");
  for (const watch of subscriptions) {
    const methods = watch.mock.calls.map(([method]) => method);
    expect(methods).toContain("core.thread.page");
    expect(methods).toContain("core.thread.pending");
    expect(methods).not.toContain("core.thread.list");
  }
});

test("search exposes the current server's hits while another is still loading", async () => {
  const { scenario } = setup();
  await screen.findByLabelText("Filter threads");
  const client = scenario.client("A");
  const delayed = Promise.withResolvers<void>();
  const original = client.watch.bind(client);
  vi.spyOn(client, "watch").mockImplementation(async (...args) => {
    if (args[0] === "core.thread.page") await delayed.promise;
    return original(...args);
  });
  click("Command palette");
  const input = screen.getByLabelText("Search commands and resources");
  fireEvent.change(input, { target: { value: "Review" } });
  await screen.findByRole("button", {
    name: "Review release notes · Studio B",
  });
  expect(
    screen.getByRole("status", { name: "Searching threads…" }),
  ).toBeTruthy();
  await act(async () => delayed.resolve());
  await screen.findByRole("button", {
    name: "Review release notes · Studio A",
  });
  expect(
    screen.queryByRole("status", { name: "Searching threads…" }),
  ).toBeNull();
});

test("the notification stack groups repeats and keeps recent events separate from attention", async () => {
  const { runtime, model } = setup();
  await screen.findByLabelText("Filter threads");
  let emit!: (message: string) => void;
  let remove!: () => void;
  act(() => {
    remove = runtime.register({
      id: "build",
      activate({ notifications }) {
        emit = (message) => notifications.toast({ type: "success", message });
      },
    });
    for (const text of ["First", "Second", "Third", "Fourth", "Fourth"])
      emit(text);
  });
  const stack = within(screen.getByRole("region", { name: "Notifications" }));
  expect(stack.getAllByRole("status").map((el) => el.textContent)).toEqual([
    "Fourth",
    "Third",
    "Second",
  ]);
  click("Dismiss Fourth");
  expect(stack.queryByText("Fourth")).toBeNull();
  click("Attention center (0)");
  const dialog = within(screen.getByRole("dialog"));
  const recent = dialog.getByRole("tab", { name: "Recent" });
  fireEvent.click(recent);
  expect(dialog.getAllByText("Fourth")).toHaveLength(1);
  expect(dialog.getByText("First")).toBeTruthy();
  act(() => remove());
  expect(dialog.queryByText("Fourth")).toBeNull();
  click("Close notifications");
  act(() => {
    runtime.register({
      id: "account",
      activate({ notifications }) {
        notifications.toast({ type: "info", message: "Account event" });
      },
    });
  });
  expect(screen.getByText("Account event")).toBeTruthy();
  let id = "";
  act(() => {
    id = model.addGroup("Other");
  });
  fireEvent.change(screen.getByLabelText("Workspace"), {
    target: { value: id },
  });
  expect(screen.queryByText("Account event")).toBeNull();
  click("Attention center (0)");
  fireEvent.click(screen.getByRole("tab", { name: "Recent" }));
  expect(screen.queryByText("Account event")).toBeNull();
});

test("dismissing a permission notification leaves the live request actionable", async () => {
  const { scenario } = setup();
  await screen.findByLabelText("Filter threads");
  const thread = createCoreClient(scenario.client("B")).core.thread;
  await thread.send({ id: "1", text: "wait" });
  fireEvent.click(
    await screen.findByRole("button", { name: "Dismiss Permission required" }),
  );
  click("Attention center (1)");
  expect(
    screen
      .getByRole("tab", { name: /Needs attention/ })
      .getAttribute("aria-selected"),
  ).toBe("true");
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: /Studio B/,
    }),
  );
  expect(location.pathname).toBe("/w/default/s/B/threads/1");
  expect(screen.queryByText("Permission required")).toBeNull();
});

test("the bell and pointer pause only the remaining toast time", async () => {
  const { runtime } = setup();
  await screen.findByLabelText("Filter threads");
  vi.useFakeTimers();
  try {
    const advance = (ms: number) =>
      act(() => {
        vi.advanceTimersByTime(ms);
      });
    act(() => {
      runtime.publish("core", { type: "success", message: "Saved" });
      runtime.publish("core", {
        type: "info",
        message: "Archived",
        action: (dismiss) => <button onClick={dismiss}>Undo</button>,
      });
    });
    advance(3000);
    const undo = screen.getByText("Undo");
    fireEvent.mouseEnter(undo);
    advance(1000);
    expect(screen.queryByText("Saved")).toBeNull();
    advance(8000);
    fireEvent.mouseLeave(undo);
    click("Attention center (0)");
    advance(8000);
    click("Close notifications");
    advance(4999);
    expect(screen.getByText("Undo")).toBeTruthy();
    advance(1);
    expect(screen.queryByText("Undo")).toBeNull();
  } finally {
    vi.useRealTimers();
  }
});

test("a broken module icon in Recent cannot take down the workbench", async () => {
  const { runtime } = setup();
  await screen.findByLabelText("Filter threads");
  act(() => {
    runtime.register({
      id: "example",
      activate({ notifications }) {
        notifications.toast({
          type: "info",
          display: "recent",
          message: "Build finished",
          icon() {
            throw new Error("Missing module icon");
          },
        });
      },
    });
  });
  click("Attention center (0)");
  fireEvent.click(screen.getByRole("tab", { name: "Recent" }));
  expect(screen.getByText("Build finished")).toBeTruthy();
  click("Close notifications");
  expect(screen.getByLabelText("Filter threads")).toBeTruthy();
});

test("Studio puts personal threads before agents and keeps empty views accessible", async () => {
  const runtime = createRegistry();
  runtime.register(core);
  const model = createWorkspaces(createScenario("empty-list"));
  render(
    <Provider runtime={runtime} workspaces={model}>
      <Workbench studio={{}} />
    </Provider>,
  );
  const threads = await screen.findByRole("navigation", {
    name: "Recent threads",
  });
  const agents = screen.getByRole("navigation", { name: "Agents" });
  expect(
    threads.compareDocumentPosition(agents) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
  expect(screen.getByRole("link", { name: "New thread" })).toBeTruthy();
  expect(
    within(agents).getByRole("button", { name: "New agent" }),
  ).toBeTruthy();
  fireEvent.click(screen.getByRole("link", { name: "All agents" }));
  await screen.findByText("No agents yet.");
  fireEvent.click(screen.getByRole("link", { name: "Needs you" }));
  await screen.findByText("Nothing needs your attention.");
});

test("the sidebar marks a module refresh failure until the catalog recovers", () => {
  const runtime = createRegistry();
  runtime.register(core);
  const model = createWorkspaces(createScenario("studio"));
  const message = "Could not refresh UI modules.";
  const view = (refreshFailed: boolean) => (
    <Provider runtime={runtime} workspaces={model}>
      <Workbench
        studio={{}}
        modules={{ messages: [], reload: false, refreshFailed }}
      />
    </Provider>
  );
  const { rerender } = render(view(true));
  const notice = screen.getByText(message);
  expect(notice.closest('[role="status"]')).toBeTruthy();
  expect(notice.querySelector('svg[aria-hidden="true"]')).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Reload" })).toBeNull();
  rerender(view(false));
  expect(screen.queryByText(message)).toBeNull();
});
