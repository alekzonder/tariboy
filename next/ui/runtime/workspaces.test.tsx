import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { useState } from "react";
import {
  anonymous,
  createConnection,
  session,
  type RpcClient,
} from "@tariboy/client";
import { createCoreClient, version } from "@tariboy/core-client";
import {
  Slot,
  useApiAvailable,
  useConnection,
  useMutation,
  usePreference,
  useQuery,
  useRpcClient,
  useServers,
  useWatch,
  useWorkspaceWatch,
} from "@tariboy/ui-sdk";
import { createScenario } from "../playground/scenarios";
import { Provider } from "./provider";
import { createRegistry } from "./registry";
import { createWorkspaces, validateServer } from "./workspaces";
import { core } from "../workbench/preferences";
import { Workbench } from "../workbench/shell";
import * as db from "./drafts";

vi.mock("@tariboy/client", { spy: true });

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
  history.replaceState(null, "", "/");
});

const servers = ["A", "B"].map((id, i) => ({
  id,
  name: "Local",
  url: "http://127.0.0.1:" + (31001 + i),
  mode: "local" as const,
}));
function withIdentity(call: (...args: unknown[]) => unknown) {
  return (method: string, ...args: unknown[]) =>
    method === "daemon.identity"
      ? Promise.resolve({ installation_id: "one", principal_id: "user" })
      : call(method, ...args);
}

const cursor = BigInt("9007199254740993");
type Params = { id: string; after: bigint };
const op = {
  method: "core.data",
  version,
  bind: (c: RpcClient) =>
    Object.assign((p: Params) => c.call<string>("core.data", p, version), {
      watch: (
        p: Params,
        next: (s: string) => void,
        error: (e: Error) => void,
      ) => c.watch("core.data", p, next, error, version),
    }),
};
const params = { id: "42", after: cursor };
function registry() {
  const runtime = createRegistry();
  runtime.register(core);
  return runtime;
}

test.each([false, true])(
  "sharesEarlyWatch, leave before ACK = %s",
  async (early) => {
    const ack = Promise.withResolvers<() => Promise<void>>();
    const stop = vi.fn(async () => {});
    const read = vi.fn();
    const watch = vi.fn((_method, p, next) => {
      next(p.after.toString());
      return ack.promise;
    });
    const model = createWorkspaces({
      servers: servers.slice(0, 1),
      client: () => ({
        call: read,
        watch,
        stream: vi.fn(),
        watchThread: vi.fn(),
      }),
    });
    const runtime = registry();
    function Row({ reverse = false }) {
      const { data } = useWatch(
        op,
        reverse ? { after: cursor, id: "42" } : params,
        { serverId: "A" },
      );
      return <span>{data}</span>;
    }
    const view = (n: number) => (
      <Provider runtime={runtime} workspaces={model}>
        {n >= 1 && <Row />}
        {n >= 2 && <Row reverse />}
      </Provider>
    );
    const { rerender } = render(view(2));
    await waitFor(() =>
      expect(screen.getAllByText(String(cursor))).toHaveLength(2),
    );
    expect([watch.mock.calls.length, read.mock.calls.length]).toEqual([1, 0]);
    if (!early) await act(async () => ack.resolve(stop));
    rerender(view(1));
    expect(stop).not.toHaveBeenCalled();
    act(() => watch.mock.calls[0][2]("new snapshot"));
    await screen.findByText("new snapshot");
    rerender(view(0));
    if (early) await act(async () => ack.resolve(stop));
    await waitFor(() => expect(stop).toHaveBeenCalledOnce());
  },
);

test("partialWorkspace", async () => {
  const list = {
    method: "core.thread.list",
    version,
    bind: (c: RpcClient) => createCoreClient(c).core.thread.list,
  };
  const model = createWorkspaces({
    servers,
    client: () => ({
      call: vi.fn(),
      stream: vi.fn(),
      watchThread: vi.fn(),
      watch: vi.fn(async (_method, _params, next) => {
        next([{ id: "42" }]);
        return async () => {};
      }),
    }),
  });
  function Rows() {
    const { data, errors, isPartial } = useWorkspaceWatch(list, {});
    return (
      <>
        {data.map(({ serverId, value }) => (
          <span key={serverId}>
            {serverId}/{value?.[0].id}
          </span>
        ))}
        {isPartial &&
          errors.map((e) => <span key={e.serverId}>{e.serverId} failed</span>)}
      </>
    );
  }
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Rows />
    </Provider>,
  );
  await screen.findByText("A/42");
  await screen.findByText("B/42");
  await act(async () => model.disconnect("B"));
  await screen.findByText("B failed");
  expect(screen.queryByText("B/42")).toBeNull();
  expect(screen.getByText("A/42")).toBeTruthy();
});

test("isolatesProfiles", async () => {
  vi.stubGlobal("location", new URL("https://ui.example/w/default/threads"));
  const late = Promise.withResolvers<string>();
  const call = vi
    .fn()
    .mockReturnValueOnce(late.promise)
    .mockResolvedValue("Bob");
  const close = vi.fn(),
    login = vi.fn(),
    logout = vi.fn();
  const fake = {
    login,
    logout,
    close,
    call: withIdentity(call),
    refresh: async () => ({ "x-tariboy-apis": { core: version } }),
    watch: vi.fn(async () => async () => {}),
    stream: vi.fn(),
    watchThread: vi.fn(),
  };
  vi.mocked(createConnection).mockImplementation(
    () => fake as unknown as ReturnType<typeof createConnection>,
  );
  const model = createWorkspaces({
    servers: [{ ...servers[0], mode: "secure", url: "https://a.example/" }],
  });
  function Reader() {
    const { status } = useConnection("A");
    const rpc = useRpcClient("A");
    const [draft, setDraft] = usePreference("draft", "", {
      scope: "server",
      serverId: "A",
    });
    const { data } = useQuery(op, params, { serverId: "A" });
    return (
      <button onClick={() => setDraft("private")}>
        {[
          status,
          data,
          draft,
          "close" in rpc || "login" in rpc ? "unsafe" : "safe",
        ].join("/")}
      </button>
    );
  }
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Reader />
    </Provider>,
  );
  await act(async () =>
    model.login("A", { user: "alice", password: "secret" }),
  );
  expect(createConnection).toHaveBeenCalledWith({
    telemetry: expect.any(Function),
    baseUrl: "https://a.example/",
    auth: session(),
  });
  expect(login).toHaveBeenCalledWith({ user: "alice", password: "secret" });
  fireEvent.click(await screen.findByText("connected///safe"));
  await screen.findByText("connected//private/safe");
  expect(JSON.stringify(localStorage)).not.toMatch(/private|secret|alice/);
  await act(async () => model.disconnect("A"));
  expect(logout).toHaveBeenCalledOnce();
  expect(close).toHaveBeenCalledOnce();
  await act(async () => model.login("A", { user: "bob", password: "other" }));
  await screen.findByText("connected/Bob//safe");
  await act(async () => late.resolve("Alice"));
  expect(screen.getByText("connected/Bob//safe")).toBeTruthy();
});

test("discovery changes with modules and interrupted commands are never replayed", async () => {
  let change!: () => void;
  const call = vi.fn().mockRejectedValue(new Error("lost"));
  const refresh = vi
    .fn()
    .mockResolvedValueOnce({
      "x-tariboy-apis": { core: version, echo: "1.2.0" },
    })
    .mockResolvedValue({ "x-tariboy-apis": { core: version, echo: "2.0.0" } });
  const fake = {
    call: withIdentity(call),
    refresh,
    close: vi.fn(),
    watch: vi.fn(async (method, _params, next) => {
      expect(method).toBe("core.module.list");
      change = () => next([]);
      return async () => {};
    }),
  };
  vi.mocked(createConnection).mockImplementation(
    () => fake as unknown as ReturnType<typeof createConnection>,
  );
  const model = createWorkspaces({ servers: servers.slice(0, 1) });
  function Commands() {
    const requires = { api: "echo", version: "1.1.0" };
    const targets = useServers(requires);
    const available = useApiAvailable({ ...requires, serverId: "A" });
    const { mutate, error } = useMutation(op, {
      serverId: "A",
      strategy: "pending",
    });
    return (
      <button onClick={() => mutate(params).catch(() => {})}>
        {[targets.length, available, error?.message].join("/")}
      </button>
    );
  }
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Commands />
    </Provider>,
  );
  fireEvent.click(await screen.findByText("1/true/"));
  expect(createConnection).toHaveBeenCalledWith({
    telemetry: expect.any(Function),
    baseUrl: servers[0].url,
    auth: anonymous(),
  });
  await screen.findByText("1/true/lost");
  await act(async () => change());
  await screen.findByText("0/false/lost");
  expect(call).toHaveBeenCalledOnce();
});

test("rejects unsafe targets before saving or connecting", () => {
  for (const url of [
    "https://remote.test",
    "http://127.0.0.1.example",
    "http://user:pass@localhost",
    "http://localhost/?token=s",
    "http://localhost/#ticket",
  ]) {
    expect(() => validateServer({ ...servers[0], url })).toThrow();
  }
  expect(() => validateServer({ ...servers[0], mode: "secure" })).toThrow();
});

function mockDialogs() {
  Object.assign(HTMLDialogElement.prototype, {
    showModal(this: HTMLDialogElement) {
      this.open = true;
    },
    close(this: HTMLDialogElement) {
      this.open = false;
    },
  });
}

test("Default is seeded once, membership and names survive switching and reload", async () => {
  mockDialogs();
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({ default_server: servers[0] })),
  );
  vi.mocked(createConnection).mockImplementation(
    () =>
      ({
        close: vi.fn(),
        refresh: vi.fn().mockRejectedValue(new Error()),
      }) as unknown as ReturnType<typeof createConnection>,
  );
  const mount = () =>
    render(
      <Provider runtime={registry()}>
        <Workbench />
      </Provider>,
    );
  const first = mount();
  fireEvent.click(
    await screen.findByRole("button", { name: "Workspace settings" }),
  );
  await screen.findByText(servers[0].url);
  fireEvent.click(screen.getByText("New workspace"));
  fireEvent.change(screen.getByLabelText("Workspace name"), {
    target: { value: "Project" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Create workspace" }));
  const id = location.pathname;
  expect(id).not.toBe("/w/default/threads");
  fireEvent.click(screen.getByLabelText("Include Local"));
  fireEvent.click(screen.getByLabelText("Edit Local"));
  fireEvent.change(screen.getByLabelText("Server name"), {
    target: { value: "Renamed" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save server" }));
  first.unmount();
  mount();
  fireEvent.click(
    await screen.findByRole("button", { name: "Workspace settings" }),
  );
  expect(
    screen.getByLabelText<HTMLInputElement>("Include Renamed").checked,
  ).toBe(true);
  fireEvent.click(screen.getByLabelText("Delete workspace"));
  fireEvent.click(screen.getByText("Confirm deletion"));
  expect(
    screen.getByLabelText<HTMLInputElement>("Include Renamed").checked,
  ).toBe(true);
  expect(fetch).toHaveBeenCalledOnce();
});

test("version checks reuse transport discovery", async () => {
  const sdk =
    await vi.importActual<typeof import("@tariboy/client")>("@tariboy/client");
  const catalog = { "x-tariboy-apis": { core: "1.2.0" }, methods: [] };
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json(catalog)),
  );
  const c = sdk.createConnection({
    baseUrl: servers[0].url,
    auth: sdk.anonymous(),
  });
  expect(await c.refresh()).toEqual(catalog);
  await expect(c.call("core.missing", {}, version)).rejects.toBeInstanceOf(
    sdk.CompatibilityError,
  );
  expect(fetch).toHaveBeenCalledOnce();
  expect(sdk.compatible("1.2.0", "1.2.1")).toBe(true);
  expect(sdk.compatible("1.1.9", "1.2.0")).toBe(false);
  c.close();
});

test("preferences follow the module, workspace and server scope", async () => {
  const model = createWorkspaces({
    servers,
    client: () => ({
      call: vi.fn(),
      watch: vi.fn(),
      stream: vi.fn(),
      watchThread: vi.fn(),
    }),
  });
  const runtime = registry();
  for (const id of ["one", "two"]) {
    runtime.register({
      id,
      activate({ slots }) {
        slots.register("sidebar.sections", {
          id: "settings",
          component: function Values() {
            const [device, setDevice] = usePreference("same", 0, {
              scope: "device",
            });
            const [group, setGroup] = usePreference("same", 0, {
              scope: "workspace",
            });
            const [a, setA] = usePreference("same", 0, {
              scope: "server",
              serverId: "A",
            });
            const [b] = usePreference("same", 0, {
              scope: "server",
              serverId: "B",
            });
            return (
              <button
                onClick={() => {
                  setDevice(1);
                  setGroup(2);
                  setA(3);
                }}
              >
                {[id, device, group, a, b].join("-")}
              </button>
            );
          },
        });
      },
    });
  }
  const id = model.addGroup("Project");
  model.include(id, "A", true);
  const fetch = vi.spyOn(window, "fetch");
  render(
    <Provider runtime={runtime} workspaces={model}>
      <Workbench />
    </Provider>,
  );
  fireEvent.click(await screen.findByText("one-0-0-0-0"));
  await screen.findByText("one-1-2-3-0");
  expect(screen.getByText("two-0-0-0-0")).toBeTruthy();
  fireEvent.click(screen.getByRole("link", { name: "New thread" }));
  fireEvent.change(screen.getByLabelText("Workspace"), {
    target: { value: id },
  });
  await screen.findByText("one-1-0-3-0");
  fireEvent.change(screen.getByLabelText("Workspace"), {
    target: { value: "default" },
  });
  await screen.findByText("one-1-2-3-0");
  expect(location.pathname).toBe("/w/default/threads/new");
  expect(fetch).not.toHaveBeenCalled();
});

test("reconnect restores reads only and a later frame cannot leak across sign out", async () => {
  const call = vi.fn().mockRejectedValue(new Error("lost"));
  const watch = vi.fn(async (_method, _params, next) => {
    next("online");
    return async () => {};
  });
  const fake = {
    call: withIdentity(call),
    watch,
    close: vi.fn(),
    logout: vi.fn(),
    reconnect: vi.fn(),
    refresh: async () => ({ "x-tariboy-apis": { core: version } }),
  };
  vi.mocked(createConnection).mockImplementation(
    () => fake as unknown as ReturnType<typeof createConnection>,
  );
  const model = createWorkspaces({ servers: servers.slice(0, 1) });
  function Row() {
    const { data } = useWatch(op, params, { serverId: "A" });
    const { status } = useConnection("A");
    const { mutate, optimistic } = useMutation(op, {
      serverId: "A",
      strategy: "optimistic",
    });
    return (
      <button onClick={() => mutate(params).catch(() => {})}>
        {[status, data, optimistic?.id].join("/")}
      </button>
    );
  }
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Row />
    </Provider>,
  );
  fireEvent.click(await screen.findByText("connected/online/"));
  await waitFor(() => expect(call).toHaveBeenCalledOnce());
  const rpc = model.connections.rpc("A");
  const moduleError = watch.mock.calls[0] as unknown as [
    string,
    object,
    unknown,
    (error: Error) => void,
  ];
  act(() => moduleError[3](new Error("socket closed")));
  await screen.findByText("offline/online/");
  await act(async () => model.reconnect("A"));
  await screen.findByText("connected/online/");
  expect(fake.reconnect).toHaveBeenCalledExactlyOnceWith({ restore: true });
  expect(call).toHaveBeenCalledOnce();
  const receive = vi.fn();
  await rpc.watch("core.data", params, receive, vi.fn());
  receive.mockClear();
  await act(async () => model.disconnect("A"));
  watch.mock.calls.at(-1)![2]("old profile");
  expect(receive).not.toHaveBeenCalled();
  await expect(rpc.call("core.write", {}, version)).rejects.toThrow(
    "unavailable",
  );
});

test("corrupt local settings do not get replaced silently", async () => {
  localStorage.setItem("tariboy.workspaces", "broken");
  const model = createWorkspaces();
  const fetch = vi.spyOn(window, "fetch");
  await model.load(new AbortController().signal);
  expect(model.store.getState().warning).toBeTruthy();
  expect(fetch).not.toHaveBeenCalled();
  expect(localStorage.getItem("tariboy.workspaces")).toBe("broken");
});

test.each(["forget", "address replacement"])(
  "%s clears only the old prefix",
  async (action) => {
    const clearDrafts = vi
      .spyOn(db, "clearDrafts")
      .mockResolvedValue(undefined);
    localStorage.setItem(
      "tariboy.workspaces",
      JSON.stringify({
        servers,
        groups: [{ id: "default", name: "Default", serverIds: ["A", "B"] }],
      }),
    );
    vi.mocked(createConnection).mockImplementation(
      () =>
        ({
          close: vi.fn(),
          logout: vi.fn(),
          refresh: vi.fn().mockRejectedValue(new Error()),
        }) as unknown as ReturnType<typeof createConnection>,
    );
    const model = createWorkspaces();
    await model.load(new AbortController().signal);
    if (action === "forget") model.forget("A");
    else
      model.saveServer(
        "default",
        { ...servers[0], url: "http://127.0.0.1:31003" },
        "A",
      );
    expect(clearDrafts).toHaveBeenCalledExactlyOnceWith([
      location.origin,
      "A",
      servers[0].url,
    ]);
  },
);

test("optimistic overlays roll back without exposing the previous target", async () => {
  const failed = Promise.withResolvers<string>();
  const call = vi.fn().mockReturnValueOnce(failed.promise);
  const model = createWorkspaces({
    servers,
    client: () => ({
      call,
      watch: vi.fn(),
      stream: vi.fn(),
      watchThread: vi.fn(),
    }),
  });
  const runtime = registry();
  const seen: string[] = [];
  function Rename({ id }: { id: string }) {
    const { mutate, optimistic, error } = useMutation(op, {
      serverId: id,
      strategy: "optimistic",
    });
    const text = [id, optimistic?.id, error?.message].join("/");
    seen.push(text);
    return (
      <button onClick={() => mutate(params).catch(() => {})}>{text}</button>
    );
  }
  const view = (id: string) => (
    <Provider runtime={runtime} workspaces={model}>
      <Rename id={id} />
    </Provider>
  );
  const { rerender } = render(view("A"));
  fireEvent.click(await screen.findByText("A//"));
  await screen.findByText("A/42/");
  await act(async () => failed.reject(new Error("rejected")));
  await screen.findByText("A//rejected");
  rerender(view("B"));
  await screen.findByText("B//");
  expect(seen).not.toContain("B//rejected");
});

test.each(["sign out", "change endpoint"])(
  "%s clears local screen and widget state and server routes",
  async (reason) => {
    const path = "/w/default/s/A/m/editor/edit/42";
    vi.stubGlobal("location", new URL("https://ui.example" + path));
    vi.mocked(createConnection).mockImplementation(
      () =>
        ({
          login: vi.fn(),
          close: vi.fn(),
          logout: vi.fn(),
          refresh: async () => ({ "x-tariboy-apis": { core: version } }),
          watch: vi.fn(async () => async () => {}),
        }) as unknown as ReturnType<typeof createConnection>,
    );
    const server = {
      ...servers[0],
      mode: "secure" as const,
      url: "https://a.example",
    };
    const model = createWorkspaces({ servers: [server] });
    const runtime = registry();
    function Draft() {
      const [draft, setDraft] = useState("");
      return (
        <input
          aria-label="Draft"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
        />
      );
    }
    runtime.register({
      id: "editor",
      activate({ screens, slots }) {
        screens.register({
          id: "edit",
          scope: "server",
          path: "edit/:id",
          component: Draft,
        });
        slots.register("sidebar.sections", { id: "edit", component: Draft });
      },
    });
    render(
      <Provider runtime={runtime} workspaces={model}>
        <Workbench />
      </Provider>,
    );
    await act(async () =>
      model.login("A", { user: "alice", password: "secret" }),
    );
    expect(model.paths.has("default")).toBe(true);
    const drafts = screen.getAllByLabelText("Draft");
    expect(drafts).toHaveLength(2);
    for (const field of drafts)
      fireEvent.change(field, { target: { value: "Private" } });
    expect(screen.getAllByDisplayValue("Private")).toHaveLength(2);
    await act(async () => {
      if (reason === "sign out") await model.disconnect("A");
      else
        model.saveServer(
          "default",
          { ...server, url: "https://new.example" },
          "A",
        );
    });
    await act(async () =>
      model.login("A", { user: "bob", password: "secret" }),
    );
    expect(location.pathname).toBe(path);
    expect(screen.getAllByLabelText("Draft")).toHaveLength(2);
    expect(screen.queryAllByDisplayValue("Private")).toEqual([]);
    expect(model.paths.has("default")).toBe(false);
  },
);

test("a stale tab cannot overwrite edits or restore a forgotten server", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({
        default_server: {
          ...servers[0],
          mode: "secure",
          url: "https://a.example",
        },
      }),
    ),
  );
  const first = createWorkspaces(),
    second = createWorkspaces();
  const { signal } = new AbortController();
  await first.load(signal);
  const project = first.addGroup("Project");
  await second.load(signal);
  first.forget(first.store.getState().servers[0].id);
  first.rename("default", "Updated");
  second.select(project);
  const restored = createWorkspaces();
  await restored.load(signal);
  expect(restored.store.getState().active).toBe(project);
  expect(restored.store.getState().servers).toEqual([]);
  expect(restored.store.getState().groups[0].name).toBe("Updated");
  second.rename("default", "Stale");
  expect(second.store.getState().warning).toContain("another tab");
  const latest = createWorkspaces();
  await latest.load(signal);
  expect(latest.store.getState().groups[0].name).toBe("Updated");
  expect(latest.store.getState().servers).toEqual([]);
});

test("HTTP UI refuses secure credentials in settings and the connection owner", async () => {
  mockDialogs();
  vi.stubGlobal("location", new URL("http://localhost/w/default/threads"));
  const model = createWorkspaces({
    servers: [{ ...servers[0], mode: "secure", url: "https://a.example" }],
  });
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Workbench />
    </Provider>,
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "Workspace settings" }),
  );
  const button = screen.queryByLabelText("Sign in to Local");
  if (button) fireEvent.click(button);
  expect(screen.queryByLabelText("Password")).toBeNull();
  expect(screen.getByText(/open.*HTTPS/i)).toBeTruthy();
  await act(async () =>
    model.login("A", { user: "alice", password: "secret" }),
  );
  expect(createConnection).not.toHaveBeenCalled();
});

test("module APIs narrow server and watch access and disposal stops the final subscription", async () => {
  const stop = vi.fn(async () => {});
  const watch = vi.fn(async () => stop);
  const model = createWorkspaces({
    servers,
    apis: (id) => ({
      core: version,
      required: id === "A" ? "1.0.0" : "2.0.0",
      extra: "1.0.0",
    }),
    client: () => ({
      call: vi.fn(),
      watch,
      stream: vi.fn(),
      watchThread: vi.fn(),
    }),
  });
  const runtime = registry();
  function Row() {
    const servers = useServers();
    const optional = useApiAvailable({
      serverId: "A",
      api: "extra",
      version: "1.0.0",
    });
    useWorkspaceWatch(op, params);
    return (
      <p>
        Targets {servers.map((s) => s.id).join()} optional {String(optional)}
      </p>
    );
  }
  const remove = runtime.register(
    {
      id: "sample",
      activate({ slots }) {
        slots.register("sample.targets", { id: "section", component: Row });
      },
    },
    { required: { required: "1.0.0" }, optional: { extra: "1.1.0" } },
  );
  render(
    <Provider runtime={runtime} workspaces={model}>
      <Slot name="sample.targets" />
    </Provider>,
  );
  await screen.findByText("Targets A optional false");
  await waitFor(() => expect(watch).toHaveBeenCalledOnce());
  const states = model.connections.states;
  act(() =>
    states.setState({ A: { ...states.getState().A, status: "offline" } }),
  );
  expect(screen.getByText("Targets A optional false")).toBeTruthy();
  await waitFor(() => expect(stop).toHaveBeenCalledOnce());
  await act(async () => model.reconnect("A"));
  await waitFor(() => expect(watch).toHaveBeenCalledTimes(2));
  act(() => remove());
  await waitFor(() => expect(stop).toHaveBeenCalledTimes(2));
});

test("stale workspace snapshots survive an outage and yield to an empty update", async () => {
  const changes = new Map<string, (v: string) => void>();
  const model = createWorkspaces({
    servers,
    client: (id) => ({
      call: vi.fn(),
      stream: vi.fn(),
      watchThread: vi.fn(),
      watch: vi.fn(async (_method, _params, next) => {
        if (!changes.has(id)) next(id);
        changes.set(id, next);
        return async () => {};
      }),
    }),
  });
  function Row() {
    const result = useWorkspaceWatch(op, params);
    return (
      <span>
        {result.data.map((row) => row.value).join("")}/
        {result.staleServerIds?.join("")}/{String(result.isPartial)}
      </span>
    );
  }
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Row />
    </Provider>,
  );
  await screen.findByText("AB//false");
  const states = model.connections.states;
  act(() =>
    states.setState({ B: { ...states.getState().B, status: "offline" } }),
  );
  await screen.findByText("AB/B/true");
  const previous = changes.get("B");
  await act(async () => model.reconnect("B"));
  await waitFor(() => expect(changes.get("B")).not.toBe(previous));
  expect(screen.getByText("AB/B/true")).toBeTruthy();
  act(() => changes.get("B")!(""));
  await screen.findByText("A//false");
});

test("a resource rejection after recovery replaces a cached read", async () => {
  const call = vi
    .fn()
    .mockResolvedValueOnce("cached")
    .mockRejectedValueOnce(new DOMException("late", "TimeoutError"))
    .mockRejectedValue(new Error("gone"));
  const model = createWorkspaces({
    servers: servers.slice(0, 1),
    client: () => ({
      call,
      watch: vi.fn(),
      stream: vi.fn(),
      watchThread: vi.fn(),
    }),
  });
  function Row() {
    const { data, stale, error } = useQuery(op, params, { serverId: "A" });
    return <span>{[data, !!stale, error?.message].join("/")}</span>;
  }
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Row />
    </Provider>,
  );
  await screen.findByText("cached/false/");
  const states = model.connections.states;
  act(() =>
    states.setState({ A: { ...states.getState().A, status: "offline" } }),
  );
  await screen.findByText("cached/true/Server unavailable");
  await act(async () => model.reconnect("A"));
  await screen.findByText("cached/true/late");
  act(() =>
    states.setState({ A: { ...states.getState().A, status: "offline" } }),
  );
  await act(async () => model.reconnect("A"));
  await screen.findByText("/false/gone");
});

test("an outage before the first upload turns launch into an editable draft", async () => {
  const scenario = createScenario("studio");
  const pending = Promise.withResolvers<() => Promise<void>>();
  const watch = vi
    .spyOn(scenario.client("B"), "watchThread")
    .mockReturnValueOnce(pending.promise);
  const api = scenario.threadAttachments("B");
  const upload = vi.spyOn(api, "upload");
  const model = createWorkspaces({ ...scenario, threadAttachments: () => api });
  history.replaceState(null, "", "/w/default/threads");
  render(
    <Provider runtime={registry()} workspaces={model}>
      <Workbench studio={{ reset: true }} />
    </Provider>,
  );
  fireEvent.click(
    await screen.findByRole("button", { name: /tariboy-store.*Studio B/ }),
  );
  fireEvent.change(screen.getByLabelText("Choose files"), {
    target: { files: [new File(["log"], "first.log")] },
  });
  const input = screen.getByLabelText("Message");
  fireEvent.change(input, { target: { value: "initial" } });
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", {
        name: "Start thread and send",
      }).disabled,
    ).toBe(false),
  );
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(watch).toHaveBeenCalledOnce());
  const states = model.connections.states;
  act(() =>
    states.setState({ B: { ...states.getState().B, status: "offline" } }),
  );
  const draft = screen.getByLabelText<HTMLTextAreaElement>("Message");
  expect(draft.disabled).toBe(false);
  fireEvent.change(draft, { target: { value: "edited" } });
  await act(async () => pending.resolve(async () => {}));
  await act(async () => model.reconnect("B"));
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Send" }).disabled,
    ).toBe(false),
  );
  expect(upload).not.toHaveBeenCalled();
  expect(draft.value).toBe("edited");
  fireEvent.keyDown(draft, { key: "Enter" });
  await waitFor(() => expect(upload).toHaveBeenCalledOnce());
  scenario.reset();
});
