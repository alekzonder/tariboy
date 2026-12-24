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
import { threads } from "../features/threads";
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
  change("Sidebar width", "360");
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
  expect(screen.getByLabelText<HTMLSelectElement>("Sidebar width").value).toBe(
    "360",
  );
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
