import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
  fireEvent,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import type { CoreAgentActivityResult as Page } from "@tariboy/core-client";
import { createRegistry } from "../runtime/registry";
import { createWorkspaces } from "../runtime/workspaces";
import { createScenario } from "../playground/scenarios";
import { Provider } from "../runtime/provider";
import { Workbench } from "./shell";
import { core } from "./preferences";
import {
  useAgentActivity,
  type AgentRow,
} from "../features/threads/agents/activity";

Object.assign(HTMLDialogElement.prototype, {
  showModal(this: HTMLDialogElement) {
    this.open = true;
  },
  close(this: HTMLDialogElement) {
    this.open = false;
  },
});
afterEach(() => {
  cleanup();
  history.replaceState(null, "", "/");
});
const agent = {
  name: "developer",
  running: true,
  image: "team",
  digest: "sha256:1",
  harness: "codex",
};
const first = { items: [{ agent }], revision: BigInt(1) };
function setup(page: Page = first, failed = false) {
  const scenario = createScenario("multiple-servers");
  const runtime = createRegistry();
  runtime.register(core);
  let change!: (value: Page) => void;
  const watches = scenario.servers.map(({ id }) => {
    const client = scenario.client(id);
    const watch = client.watch.bind(client);
    return vi.spyOn(client, "watch").mockImplementation(async (...args) => {
      if (args[0] !== "core.agent.activity") return watch(...args);
      if (id === "B" && failed) throw Error("Unavailable");
      if (id === "A") change = args[2];
      args[2](id === "A" ? page : first);
      return async () => {};
    });
  });
  const model = createWorkspaces(scenario);
  let rows: AgentRow[] = [];
  function Probe() {
    rows = useAgentActivity().rows;
    return null;
  }
  function show() {
    render(
      <Provider runtime={runtime} workspaces={model}>
        <Probe />
        <Workbench studio={{}} />
      </Provider>,
    );
  }
  return {
    model,
    watches,
    show,
    client: scenario.client("A"),
    rows: () => rows,
    update: (value: Page) => change(value),
  };
}

test("same names stay separate", async () => {
  const app = setup();
  app.show();
  const threads = within(
    await screen.findByRole("navigation", { name: "Recent threads" }),
  );
  const agents = within(
    await screen.findByRole("navigation", { name: "Agents" }),
  );
  await waitFor(() => expect(agents.getAllByText("developer")).toHaveLength(2));
  const rows = app.rows();
  expect(rows.map((r) => r.serverId)).toEqual(["A", "B"]);
  expect(threads.queryByText("developer")).toBeNull();
  expect(agents.getAllByText("Idle")).toHaveLength(2);
  fireEvent.click(
    agents.getByRole("button", { name: "Pin developer · Studio B" }),
  );
  const [firstPin] = threads.getAllByRole("button", {
    name: /^Pin Review release notes/,
  });
  const pins = within(screen.getByRole("navigation", { name: "Pinned" }));
  fireEvent.click(firstPin);
  expect(threads.getByRole("heading", { name: "Today" })).toBeTruthy();
  fireEvent.click(
    pins.getByRole("button", { name: /^Unpin Review release notes/ }),
  );
  fireEvent.click(
    threads.getByRole("button", {
      name: "Pin Review release notes · Studio A",
    }),
  );
  expect(pins.getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual([
    "/w/default/s/A/threads/1",
    "/w/default/s/B/agents/developer",
  ]);
  expect(agents.getAllByText("developer")).toHaveLength(1);
  expect(threads.getAllByRole("link")).toHaveLength(1);
  const { states } = app.model.connections;
  const original = states.getState().B;
  act(() =>
    states.setState({ B: { ...original, profileId: "different-profile" } }),
  );
  await waitFor(() => expect(agents.getAllByText("developer")).toHaveLength(2));
  expect(pins.queryByText("developer")).toBeNull();
  expect(pins.getByText("Review release notes")).toBeTruthy();
  act(() => states.setState({ B: original }));
  await pins.findByText("developer");
  expect(agents.getAllByText("developer")).toHaveLength(1);
});

const busy = {
  agent: { ...agent, name: "busy" },
  latest: {
    id: "run",
    thread_id: "thread",
    agent: "busy",
    started_at: "now",
    digest: "digest",
    trigger: "mail",
    exit_code: 0,
    status: "running",
  },
};

test("an open grant edit sees a revocation while another agent's permission read is pending", async () => {
  const developer = {
    ...agent,
    execution_mode: "session",
    capabilities: ["mail"],
  };
  const app = setup({ ...first, items: [{ agent: developer }] }, true);
  const call = app.client.call.bind(app.client);
  const gate = Promise.withResolvers<void>();
  const rpc = vi
    .spyOn(app.client, "call")
    .mockImplementation(async (...args) => {
      if (args[0] === "core.image.list") return [];
      if (args[0] === "core.image.inspect")
        return { digest: agent.digest, capabilities: ["mail", "tasks"] };
      if (args[0] !== "core.thread.get") return call(...args);
      await gate.promise;
      return { id: "thread", run_id: "run" };
    });
  app.show();
  fireEvent.click(await screen.findByText("developer"));
  fireEvent.click(
    await screen.findByRole("button", { name: "Agent settings" }),
  );
  fireEvent.click(await screen.findByRole("checkbox", { name: "tasks" }));
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: "Save changes",
  });
  await waitFor(() => expect(save.disabled).toBe(false));
  act(() =>
    app.update({ revision: BigInt(2), items: [busy, { agent: developer }] }),
  );
  await waitFor(() =>
    expect(rpc.mock.calls.some(([m]) => m === "core.thread.get")).toBe(true),
  );
  act(() =>
    app.update({
      revision: BigInt(3),
      items: [busy, { agent: { ...developer, capabilities: [] } }],
    }),
  );
  await waitFor(() => expect(save.disabled).toBe(true));
  fireEvent.submit(save.form!);
  expect(rpc.mock.calls.some(([m]) => m === "core.agent.update")).toBe(false);
  gate.resolve();
  await waitFor(() =>
    expect(app.rows()[1].value.agent.capabilities).toEqual([]),
  );
});

test("a queued run change invalidates only the affected agent during a delayed scan", async () => {
  const page = { ...first, items: [busy, ...first.items] };
  const app = setup(page, true);
  const call = app.client.call.bind(app.client);
  const previous = Promise.withResolvers<void>();
  const current = Promise.withResolvers<void>();
  let scans = 0;
  vi.spyOn(app.client, "call").mockImplementation(async (...args) => {
    if (args[0] !== "core.thread.get") return call(...args);
    const old = scans++ === 0;
    await (old ? previous : current).promise;
    return {
      id: "thread",
      run_id: old ? "run" : "next",
      permissions: old ? [{ PermissionID: "old" }] : [],
    };
  });
  app.show();
  await waitFor(() => expect(scans).toBe(1));
  act(() =>
    app.update({
      revision: BigInt(2),
      items: [
        { ...busy, latest: { ...busy.latest, id: "next" } },
        ...first.items,
      ],
    }),
  );
  previous.resolve();
  await waitFor(() => expect(scans).toBe(2));
  await waitFor(() =>
    expect(app.rows().map((r) => [r.value.agent.name, r.stale])).toEqual([
      ["busy", true],
      ["developer", false],
    ]),
  );
  expect(screen.queryByText("Approval")).toBeNull();
  current.resolve();
  await waitFor(() => expect(app.rows()[0].value.latest?.id).toBe("next"));
  expect(app.rows()[0].stale).toBe(false);
});

test("global revisions during every permission scan keep unrelated agents usable", async () => {
  const page = { ...first, items: [...first.items, busy] };
  const app = setup(page, true);
  const call = app.client.call.bind(app.client);
  const scans = Array.from({ length: 4 }, () => Promise.withResolvers<void>());
  let started = 0;
  vi.spyOn(app.client, "call").mockImplementation(async (...args) => {
    if (args[0] !== "core.thread.get") return call(...args);
    await scans[started++].promise;
    return {
      id: "thread",
      run_id: "different-run",
      permissions: [{ PermissionID: "old" }],
    };
  });
  app.show();
  for (let i = 0; i < 3; i++) {
    await waitFor(() => expect(started).toBe(i + 1));
    act(() => app.update({ ...page, revision: BigInt(i + 2) }));
    scans[i].resolve();
    await waitFor(() => expect(started).toBe(i + 2));
    await waitFor(() =>
      expect(app.rows().map((r) => [r.value.agent.name, r.stale])).toEqual([
        ["developer", false],
        ["busy", true],
      ]),
    );
    expect(screen.queryByText("Approval")).toBeNull();
  }
  scans[3].resolve();
});

test("retains stale rows on reconnect and isolates another server's failure", async () => {
  const app = setup(first, true);
  app.show();
  await screen.findByText("developer");
  await screen.findByText(/Studio B · Unavailable/);
  const { states } = app.model.connections;
  const a = states.getState().A;
  act(() => states.setState({ A: { ...a, status: "offline" } }));
  expect(app.rows().map((r) => [r.serverId, r.stale])).toEqual([["A", true]]);
  act(() => states.setState({ A: a }));
  await waitFor(() => expect(app.rows()[0].stale).toBe(false));
});

test("checks permissions beyond page one with bounded reads and a single activity watch", async () => {
  const items = Array.from({ length: 101 }, (_, index) => {
    const name = "dev" + String(index).padStart(3, "0");
    return {
      agent: { ...agent, name },
      latest:
        index < 81
          ? undefined
          : {
              id: name,
              thread_id: name,
              agent: name,
              started_at: "now",
              digest: "digest",
              trigger: "mail",
              exit_code: 0,
              status: "running",
            },
    };
  });
  const page = {
    items: items.slice(0, 100),
    next: "dev099",
    revision: BigInt(1),
  };
  const app = setup(page, true);
  const call = app.client.call.bind(app.client);
  let active = 0,
    peak = 0,
    pages = 0,
    reads = 0;
  let approval = true;
  const gate = Promise.withResolvers<void>();
  vi.spyOn(app.client, "call").mockImplementation(async (...args) => {
    if (args[0] === "core.agent.activity") {
      pages++;
      expect(args[1]).toEqual({ after: "dev099" });
      return { items: items.slice(100), revision: BigInt(1) };
    }
    if (args[0] !== "core.thread.get") return call(...args);
    const { id } = args[1] as { id: string };
    reads++;
    peak = Math.max(peak, ++active);
    await gate.promise;
    active--;
    return {
      id,
      agent: id,
      run_id: id,
      permissions:
        id === "dev100" && approval ? [{ PermissionID: "check" }] : [],
    };
  });
  app.show();
  await waitFor(() => expect(active).toBeGreaterThan(0));
  act(() => {
    for (let i = BigInt(2); i <= BigInt(6); i++)
      app.update({ ...page, revision: i });
  });
  gate.resolve();
  const agents = within(
    await screen.findByRole("navigation", { name: "Agents" }),
  );
  await agents.findByText("Approval");
  expect(peak).toBeLessThanOrEqual(4);
  expect(pages).toBe(2);
  expect(reads).toBe(40);
  fireEvent.click(screen.getByRole("link", { name: "Needs you" }));
  await screen.findByRole("heading", { name: "Needs you" });
  expect(screen.getAllByText("dev100")).toHaveLength(2);
  approval = false;
  await act(async () => app.update({ ...page, revision: BigInt(7) }));
  await waitFor(() => expect(screen.queryByText("Approval")).toBeNull());
  for (const watch of app.watches) {
    const methods = watch.mock.calls.map(([method]) => method);
    expect(methods.filter((m) => m === "core.agent.activity")).toHaveLength(1);
    expect(methods).not.toContain("core.thread.get");
  }
});

test("agent filters and palette results open the right server", async () => {
  const app = setup();
  app.show();
  fireEvent.click(await screen.findByRole("link", { name: "All agents" }));
  const input = await screen.findByLabelText("Filter results");
  fireEvent.change(input, { target: { value: "nothing" } });
  await screen.findByText(/No matches. Try/);
  fireEvent.change(input, { target: { value: "TEAM" } });
  await screen.findByRole("button", { name: /Idle.*2/ });
  fireEvent.click(screen.getByRole("button", { name: /Working/ }));
  await screen.findByText(/No matches. Try/);
  fireEvent.click(screen.getByRole("button", { name: /^Search/ }));
  fireEvent.change(
    await screen.findByLabelText("Search commands and resources"),
    { target: { value: "Developer" } },
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "developer · Studio B" }),
  );
  expect(location.pathname).toBe("/w/default/s/B/agents/developer");
});

test("legacy thread lists omit agent conversations", async () => {
  const scenario = createScenario("multiple-servers");
  const runtime = createRegistry();
  runtime.register(core);
  const client = scenario.client("A");
  const watch = client.watch.bind(client);
  vi.spyOn(client, "watch").mockImplementation(async (...args) => {
    if (args[0] !== "core.thread.list") return watch(...args);
    args[2]([{ agent: "developer", id: "17", title: "Agent work" }]);
    return async () => {};
  });
  render(
    <Provider runtime={runtime} workspaces={createWorkspaces(scenario)}>
      <Workbench />
    </Provider>,
  );
  await screen.findByLabelText("Filter threads");
  expect(screen.queryByText("Agent work")).toBeNull();
});
