import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import { createConnection, HttpError } from "@tariboy/client";
import { useConversation } from "@tariboy/conversation";
import { useNewThreadSettings } from "../features/threads/new-thread-settings";
import { useDraft } from "../features/threads/delivery";
import { createScenario } from "../playground/scenarios";
import {
  createCoreClient,
  version,
  type DaemonIdentityResult,
} from "@tariboy/core-client";
import {
  useConnection,
  usePreference,
  useThreadAttachments,
} from "@tariboy/ui-sdk";
import type { Dispatch, SetStateAction } from "react";
import { Provider } from "./provider";
import { createRegistry } from "./registry";
import { createWorkspaces } from "./workspaces";
import * as db from "./drafts";

vi.mock("@tariboy/client", { spy: true });
vi.mock("./drafts", { spy: true });

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.clearAllMocks();
  localStorage.clear();
  vi.unstubAllGlobals();
});

const alice = { installation_id: "one", principal_id: "alice" };
const bob = { ...alice, principal_id: "bob" };
const server = {
  id: "A",
  mode: "secure" as const,
  name: "Studio",
  url: "https://studio.example/",
};
const settings = "newThreadSettings/v1";
const claudeSettings = JSON.stringify({
  harnesses: { claude: { effort: "high", permission_mode: "full-access" } },
});
function selectCodex(previous: string) {
  const { harnesses } = JSON.parse(previous || "{}");
  return JSON.stringify({
    harnesses: { ...harnesses, codex: { model: "custom-v2" } },
  });
}
function clearClaudePermission(previous: string) {
  const preferences = JSON.parse(previous);
  delete preferences.harnesses.claude.permission_mode;
  return JSON.stringify(preferences);
}
function fixture(key = "draft/42") {
  vi.stubGlobal("location", new URL("https://ui.example/w/default/threads"));
  localStorage.setItem(
    "tariboy.workspaces",
    JSON.stringify({
      servers: [server],
      groups: [{ id: "default", name: "Default", serverIds: ["A"] }],
    }),
  );
  const call = vi.fn().mockResolvedValue(alice);
  const watch = vi.fn<
    (
      method: string,
      params: unknown,
      next: (value: null) => void,
      error: (error: Error) => void,
    ) => Promise<() => Promise<void>>
  >(async () => async () => {});
  const reconnect = vi.fn();
  const uploadThreadAttachments = vi.fn();
  const refresh = vi.fn(
    async (): Promise<{ "x-tariboy-apis": { core: string } }> => ({
      "x-tariboy-apis": { core: version },
    }),
  );
  vi.mocked(createConnection).mockImplementation(
    () =>
      ({
        login: vi.fn(),
        logout: vi.fn(),
        close: vi.fn(),
        reconnect,
        uploadThreadAttachments,
        call,
        refresh,
        watch,
      }) as unknown as ReturnType<typeof createConnection>,
  );
  const saved = new Map<string, string>();
  vi.mocked(db.readDraft).mockImplementation(async (key) =>
    saved.get(JSON.stringify(key)),
  );
  vi.mocked(db.writeDraft).mockImplementation(async (key, value) => {
    if (value) saved.set(JSON.stringify(key), value);
    else saved.delete(JSON.stringify(key));
  });
  vi.mocked(db.updateDraft).mockImplementation(async (key, change) => {
    const value = change(saved.get(JSON.stringify(key)) ?? "");
    await db.writeDraft(key, value);
    return value;
  });
  vi.mocked(db.clearDrafts).mockImplementation(async (prefix) => {
    for (const key of saved.keys())
      if (prefix.every((id, i) => JSON.parse(key)[i] === id)) saved.delete(key);
  });
  let edit!: Dispatch<SetStateAction<string>>;
  let attachments: ReturnType<typeof useThreadAttachments>;
  function Row() {
    attachments = useThreadAttachments("A");
    const { status } = useConnection("A");
    const [draft, setDraft] = usePreference<string>(key, "", {
      scope: "server",
      serverId: "A",
      draft: true,
    });
    edit = setDraft;
    return (
      <input
        aria-label={status}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
      />
    );
  }
  async function mount() {
    const model = createWorkspaces();
    const view = render(
      <Provider runtime={createRegistry()} workspaces={model}>
        <Row />
      </Provider>,
    );
    await screen.findByLabelText("signed-out");
    const login = async (identity: DaemonIdentityResult) => {
      call.mockResolvedValue(identity);
      await act(async () =>
        model.login("A", { user: "login", password: "secret" }),
      );
    };
    return { ...view, model, login };
  }
  return {
    mount,
    saved,
    call,
    watch,
    refresh,
    reconnect,
    getEdit: () => edit,
    uploadThreadAttachments,
    getAttachments: () => attachments,
  };
}

const value = () => screen.getByLabelText<HTMLInputElement>("connected").value;
function type(value: string) {
  fireEvent.change(screen.getByLabelText("connected"), { target: { value } });
}

test("draftIsolation across reload, principal and installation changes at the same address", async () => {
  const { mount, saved, call, getEdit } = fixture();
  const first = await mount();
  await first.login(alice);
  type("private");
  const stale = getEdit();
  expect(call).toHaveBeenCalledWith(
    "daemon.identity",
    {},
    version,
    undefined,
    expect.any(Function),
  );
  expect([...saved.keys()].map((k) => JSON.parse(k))).toEqual([
    [location.origin, "A", server.url, "one", "alice", "core", "draft/42"],
  ]);
  expect(JSON.stringify(localStorage)).not.toContain("private");
  first.unmount();
  const { model, login } = await mount();
  await login(alice);
  expect(value()).toBe("private");
  await act(async () => model.reconnect("A"));
  expect(value()).toBe("private");
  call.mockResolvedValue(bob);
  await act(async () => model.reconnect("A"));
  expect(value()).toBe("");
  type("bob's draft");
  call.mockResolvedValue({ ...bob, installation_id: "two" });
  await act(async () => model.reconnect("A"));
  expect(value()).toBe("");
  type("new installation");
  act(() => stale("stale edit"));
  await act(async () => model.disconnect("A"));
  expect([...saved.values()]).toEqual(["private", "bob's draft"]);
  act(() => model.forget("A"));
  expect(saved.size).toBe(0);
});

test("late reads cannot overwrite edits, including clearing a draft", async () => {
  const { mount } = fixture();
  const old = Promise.withResolvers<string>();
  vi.mocked(db.readDraft).mockImplementationOnce(() => old.promise);
  const { login } = await mount();
  await login(alice);
  type("typed first");
  type("");
  await act(async () => old.resolve("old"));
  expect(value()).toBe("");
});

test("early functional edit preserves the other harness", async () => {
  const { mount, saved, getEdit } = fixture(settings);
  const key = [
    location.origin,
    "A",
    server.url,
    "one",
    "alice",
    "core",
    settings,
  ];
  const previous = JSON.stringify({
    harnesses: { claude: { effort: "high" } },
  });
  saved.set(JSON.stringify(key), previous);
  const pending = Promise.withResolvers<string>();
  vi.mocked(db.readDraft).mockImplementationOnce(() => pending.promise);
  const { login } = await mount();
  await login(alice);
  await act(async () => getEdit()(selectCodex));
  await act(async () => pending.resolve(previous));
  expect(JSON.parse(value()).harnesses).toEqual({
    claude: { effort: "high" },
    codex: { model: "custom-v2" },
  });
  expect(saved.get(JSON.stringify(key))).toBe(value());
});

test("stale profile cannot restore or write", async () => {
  const { mount, saved, getEdit } = fixture(settings);
  const pending = Promise.withResolvers<string>();
  vi.mocked(db.readDraft).mockImplementationOnce(() => pending.promise);
  const { model, login } = await mount();
  await login(alice);
  const stale = getEdit();
  await act(async () => model.disconnect("A"));
  await login(bob);
  await act(async () => {
    stale(selectCodex);
    pending.resolve(claudeSettings);
  });
  expect(value()).toBe("");
  expect(db.updateDraft).not.toHaveBeenCalled();
  expect([...saved.keys()].some((key) => JSON.parse(key)[4] === "bob")).toBe(
    false,
  );
});

test("commits cannot overwrite newer edits to the same preference", async () => {
  const { mount, getEdit } = fixture(settings);
  const pending = Promise.withResolvers<string>();
  vi.mocked(db.updateDraft).mockReturnValueOnce(pending.promise);
  const { login } = await mount();
  await login(alice);
  await act(async () => getEdit()(selectCodex));
  const optimistic = value();
  expect(optimistic).toContain("custom-v2");
  act(() => getEdit()(optimistic));
  await act(async () => pending.resolve(selectCodex(claudeSettings)));
  expect(value()).toBe(optimistic);
});

test("quota keeps current selection", async () => {
  const { mount, getEdit } = fixture(settings);
  vi.mocked(db.updateDraft).mockRejectedValueOnce(
    new Error("quota: custom-v2"),
  );
  const { login, model } = await mount();
  await login(alice);
  await act(async () => getEdit()(selectCodex));
  expect(value()).toContain("custom-v2");
  expect(model.store.getState().warning).toContain("saved preferences");
  expect(model.store.getState().warning).not.toContain("custom-v2");
});

async function settingsTab(mount: ReturnType<typeof fixture>["mount"]) {
  const { model, login } = await mount();
  await login(alice);
  const { result } = renderHook(() => useNewThreadSettings("A"), {
    wrapper: ({ children }) => (
      <Provider runtime={createRegistry()} workspaces={model}>
        {children}
      </Provider>
    ),
  });
  return {
    accept: (field: "model" | "permission_mode" | "effort", value: string) =>
      act(async () => result.current.accept("claude", field, value)),
    result,
  };
}

test.each(["", "read-only"])(
  "a failed grant over '%s' cannot supersede Read only from another tab",
  async (initial) => {
    const { mount, saved } = fixture(settings);
    const other = await settingsTab(mount);
    if (initial) await other.accept("permission_mode", initial);
    const { accept, result } = await settingsTab(mount);
    const previous = [...saved.values()][0] ?? "";
    let attempted = "";
    vi.mocked(db.updateDraft).mockImplementationOnce(async (_, change) => {
      attempted = change(previous);
      throw new Error("quota");
    });
    await accept("permission_mode", "full-access");
    expect(attempted).toContain("full-access");
    expect(result.current.harnesses.claude.permission_mode).toBe("full-access");
    await other.accept("permission_mode", "read-only");
    if (initial) expect([...saved.values()]).toEqual([previous]);
    await accept("effort", "high");
    expect(JSON.parse([...saved.values()][0]).harnesses).toEqual(
      result.current.harnesses,
    );
    expect(result.current.harnesses.claude).toEqual({
      permission_mode: "read-only",
      effort: "high",
    });
  },
);

test.each(["before", "after", "reselected"])(
  "a failed Default choice preserves a newer Read only (%s)",
  async (timing) => {
    const { mount, saved } = fixture(settings);
    const other = await settingsTab(mount);
    const initial = timing === "before" ? "full-access" : "read-only";
    await other.accept("permission_mode", initial);
    const { accept, result } = await settingsTab(mount);
    if (timing === "after") {
      // The transaction sees a different permission than this tab remembers.
      await other.accept("permission_mode", "ask");
      vi.mocked(db.updateDraft).mockImplementationOnce(async (_, change) => {
        change([...saved.values()][0]);
        throw new Error("quota");
      });
    } else vi.mocked(db.updateDraft).mockRejectedValueOnce(new Error("quota"));
    await accept("permission_mode", "default");
    await other.accept("permission_mode", "read-only");
    await accept("effort", "high");
    expect(result.current.harnesses.claude).toEqual({
      permission_mode: "read-only",
      effort: "high",
    });
    expect(JSON.parse([...saved.values()][0]).harnesses).toEqual(
      result.current.harnesses,
    );
  },
);

test.each(["failed read", "consecutive downgrades"])(
  "retrying a downgrade after %s keeps the latest choice over Full access",
  async (scenario) => {
    const { mount, saved } = fixture(settings);
    const other = await settingsTab(mount);
    await other.accept("permission_mode", "full-access");
    if (scenario === "failed read")
      vi.mocked(db.readDraft).mockRejectedValue(new Error("unavailable"));
    const { accept, result } = await settingsTab(mount);
    if (scenario === "consecutive downgrades") {
      vi.mocked(db.updateDraft).mockRejectedValueOnce(new Error("quota"));
      await accept("permission_mode", "default");
    }
    vi.mocked(db.updateDraft).mockRejectedValueOnce(new Error("quota"));
    await accept("permission_mode", "read-only");
    await accept("effort", "high");
    expect(result.current.harnesses.claude).toEqual({
      permission_mode: "read-only",
      effort: "high",
    });
    expect(JSON.parse([...saved.values()][0]).harnesses).toEqual(
      result.current.harnesses,
    );
  },
);

test.each(["clear", "read-only"])(
  "retrying a permission %s preserves another tab's model",
  async (policy) => {
    const { mount, getEdit, saved } = fixture(settings);
    const other = await settingsTab(mount);
    await other.accept("permission_mode", "full-access");
    const { accept, result } = await settingsTab(mount);
    vi.mocked(db.updateDraft).mockRejectedValueOnce(new Error("quota"));
    if (policy === "clear")
      await act(async () => getEdit()(clearClaudePermission));
    else await accept("permission_mode", policy);
    await other.accept("model", "custom-v2");
    await accept("effort", "high");
    expect(JSON.parse([...saved.values()][0]).harnesses).toEqual(
      result.current.harnesses,
    );
    expect(result.current.harnesses.claude).toEqual({
      model: "custom-v2",
      effort: "high",
      ...(policy === "clear" ? {} : { permission_mode: policy }),
    });
  },
);

test.each(["before", "after"])(
  "a permission clear survives a write failure %s the next accepted edit",
  async (timing) => {
    const { mount, getEdit, saved } = fixture(settings);
    await db.writeDraft(
      [location.origin, "A", server.url, "one", "alice", "core", settings],
      claudeSettings,
    );
    const pending = Promise.withResolvers<string>();
    vi.mocked(db.updateDraft).mockReturnValueOnce(pending.promise);
    const { login } = await mount();
    await login(alice);
    await act(async () => getEdit()(clearClaudePermission));
    expect(value()).not.toContain("full-access");
    const canLeave = () =>
      window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
    expect(canLeave()).toBe(false);
    if (timing === "before")
      await act(async () => pending.reject(new Error("quota")));
    await act(async () => getEdit()(selectCodex));
    if (timing === "after")
      await act(async () => pending.reject(new Error("quota")));
    expect(canLeave()).toBe(true);
    expect(JSON.parse(value()).harnesses).toEqual({
      claude: { effort: "high" },
      codex: { model: "custom-v2" },
    });
    expect([...saved.values()]).toEqual([value()]);
  },
);

test("a profile switch preserves accepted edits for the previous profile", async () => {
  const { mount, getEdit, saved, call } = fixture(settings);
  const key = [
    location.origin,
    "A",
    server.url,
    "one",
    "alice",
    "core",
    settings,
  ];
  await db.writeDraft(key, claudeSettings);
  const pending = Promise.withResolvers<string>();
  vi.mocked(db.updateDraft).mockReturnValueOnce(pending.promise);
  const { model, login } = await mount();
  await login(alice);
  await act(async () => getEdit()(selectCodex));
  const cleared = selectCodex(clearClaudePermission(claudeSettings));
  await act(async () => getEdit()(clearClaudePermission));
  call.mockResolvedValue(bob);
  await act(async () => model.reconnect("A"));
  await act(async () => pending.reject(new Error("quota")));
  expect(value()).toBe("");
  expect(saved.get(JSON.stringify(key))).toBe(cleared);
  call.mockResolvedValue(alice);
  await act(async () => model.reconnect("A"));
  expect(value()).toBe(cleared);
});

test.each(["logout", "revocation", "forget", "address replacement"])(
  "%s clears preferences despite a pending write",
  async (reason) => {
    const { mount, getEdit, saved, call } = fixture(settings);
    const pending = Promise.withResolvers<string>();
    vi.mocked(db.updateDraft).mockReturnValueOnce(pending.promise);
    const { model, login } = await mount();
    await login(alice);
    await act(async () => getEdit()(selectCodex));
    await act(async () => getEdit()(() => claudeSettings));
    await act(async () => {
      if (reason === "logout") await model.disconnect("A");
      else if (reason === "revocation") {
        call.mockRejectedValueOnce(new HttpError(403));
        await model.reconnect("A");
      } else if (reason === "forget") model.forget("A");
      else
        model.saveServer(
          "default",
          { ...server, url: "https://new.example/" },
          "A",
        );
    });
    await act(async () => pending.reject(new Error("quota")));
    expect(db.clearDrafts).toHaveBeenCalledOnce();
    expect(saved.size).toBe(0);
  },
);

test("failed or malformed identity keeps drafts in memory and hidden after reconnect", async () => {
  const { mount, call } = fixture();
  const { model, login } = await mount();
  call.mockRejectedValueOnce(new Error("unavailable"));
  await login(alice);
  type("memory only");
  expect(value()).toBe("memory only");
  expect(db.writeDraft).not.toHaveBeenCalled();
  call.mockResolvedValueOnce({ ...alice, principal_id: " " });
  await act(async () => model.reconnect("A"));
  expect(value()).toBe("");
  expect(db.readDraft).not.toHaveBeenCalled();
  call.mockRejectedValueOnce(new HttpError(401));
  await act(async () => model.reconnect("A"));
  await screen.findByLabelText("signed-out");
});

test("sign out during identity confirmation cannot reactivate a stale account", async () => {
  const { mount, call, saved } = fixture();
  const pending = Promise.withResolvers<DaemonIdentityResult>();
  const { model, login } = await mount();
  call.mockReturnValueOnce(pending.promise);
  let old!: Promise<void>;
  act(() => {
    old = model.login("A", { user: "a", password: "secret" });
  });
  await waitFor(() => expect(call).toHaveBeenCalledOnce());
  await act(async () => model.disconnect("A"));
  await login(bob);
  type("current");
  await act(async () => {
    pending.resolve(alice);
    await old;
  });
  expect(value()).toBe("current");
  expect([...saved.keys()].map((k) => JSON.parse(k)[4])).toEqual(["bob"]);
});

test("unavailable storage leaves the composer usable", async () => {
  const { mount } = fixture();
  vi.mocked(db.readDraft).mockRejectedValue(new Error("disabled"));
  vi.mocked(db.writeDraft).mockRejectedValue(new Error("quota"));
  const { login } = await mount();
  await login(alice);
  type("fallback");
  expect(value()).toBe("fallback");
});

test("a reconnect hides private text while identity is unresolved and invalidates old RPC references on change", async () => {
  const { mount, call, getEdit } = fixture();
  const { model, login } = await mount();
  await login(alice);
  type("private");
  const stale = getEdit();
  const rpc = model.connections.rpc("A");
  const identity = Promise.withResolvers<DaemonIdentityResult>();
  call.mockReturnValueOnce(identity.promise);
  let pending!: Promise<void>;
  act(() => {
    pending = model.reconnect("A");
  });
  await screen.findByLabelText("connecting");
  expect(screen.queryByDisplayValue("private")).toBeNull();
  await act(async () => {
    identity.resolve(bob);
    await pending;
  });
  act(() => stale("discard"));
  expect(value()).toBe("");
  await expect(rpc.call("core.thread.send", {}, version)).rejects.toThrow(
    "unavailable",
  );
});

test("draftIsolation survives eviction of the inactive timeline and matching thread IDs on two servers", async () => {
  vi.stubGlobal("location", new URL("https://ui.example/w/default/threads"));
  const scenario = createScenario("reading-position");
  const model = createWorkspaces(scenario);
  const registry = createRegistry();
  const thread = createCoreClient(scenario.client("A")).core.thread;
  const [row] = (await thread.history({ id: "1" }))!;
  const source = {
    ...thread,
    historyPage: undefined,
    history: async () => [{ ...row, Text: "x".repeat(2200000) }],
  };
  const view = renderHook(
    (serverId: string) => {
      const { profileId } = useConnection(serverId);
      const [text, edit] = useDraft(serverId, "1");
      const { ids, isLoading } = useConversation(
        { serverId, profileId: profileId ?? "", id: "1" },
        source,
      );
      return { text, edit, ids, isLoading };
    },
    {
      initialProps: "A",
      wrapper: ({ children }) => (
        <Provider runtime={registry} workspaces={model}>
          {children}
        </Provider>
      ),
    },
  );
  await waitFor(() => expect(view.result.current.ids).toHaveLength(1));
  act(() => view.result.current.edit("on A"));
  view.rerender("B");
  await waitFor(() => expect(view.result.current.isLoading).toBe(false));
  expect(view.result.current.text).toBe("");
  act(() => view.result.current.edit("on B"));
  view.rerender("A");
  expect(view.result.current.ids).toHaveLength(0);
  expect(view.result.current.text).toBe("on A");
  view.unmount();
  scenario.reset();
});

test.each(["logout", "revocation"])(
  "%s clears the last verified draft after identity becomes unavailable",
  async (reason) => {
    const { mount, saved, call } = fixture();
    const { model, login } = await mount();
    await login(alice);
    type("private");
    if (reason === "logout") call.mockRejectedValueOnce(new Error("offline"));
    else call.mockResolvedValueOnce({ ...alice, installation_id: "" });
    await act(async () => model.reconnect("A"));
    expect(value()).toBe("");
    type("memory only");
    expect([...saved.values()]).toEqual(["private"]);
    if (reason === "logout") await act(async () => model.disconnect("A"));
    else {
      call.mockRejectedValueOnce(new HttpError(403));
      await act(async () => model.reconnect("A"));
    }
    await screen.findByLabelText("signed-out");
    await login(alice);
    expect(value()).toBe("");
    expect(saved.size).toBe(0);
  },
);

test.each(["forget", "edit"])(
  "a stale %s cannot delete another tab's drafts after an address change",
  async (action) => {
    const { mount, saved } = fixture();
    const { model, login } = await mount();
    const stale = createWorkspaces();
    await stale.load(new AbortController().signal);
    await login(alice);
    type("old endpoint");
    const next = {
      ...server,
      mode: "secure" as const,
      url: "https://next.example/",
    };
    act(() => model.saveServer("default", next, "A"));
    expect(saved.size).toBe(0);
    await login(alice);
    type("new endpoint");
    if (action === "forget") stale.forget("A");
    else
      stale.saveServer(
        "default",
        { ...next, url: "https://temporary.example/" },
        "A",
      );
    expect(stale.store.getState().warning).toContain("another tab");
    expect([...saved.values()]).toEqual(["new endpoint"]);
    expect(db.clearDrafts).toHaveBeenCalledExactlyOnceWith([
      location.origin,
      "A",
      server.url,
    ]);
  },
);

test.each([alice, bob])(
  "reconnect holds the restored stream until identity $principal_id is known",
  async (identity) => {
    const { mount, call } = fixture();
    let batch!: () => Promise<void>;
    let pending!: Promise<void>;
    let processed = false;
    const receive = vi.fn();
    const { model, login } = await mount();
    await login(alice);
    const transport = vi.mocked(createConnection).mock.results[0]
      .value as ReturnType<typeof createConnection>;
    transport.stream = vi.fn(async (_method, _params, _cursor, next) => {
      batch = async () => {
        await next({
          generation: "g",
          seq: BigInt(1),
          events: [],
          gap: false,
          subscription_id: "s",
        });
        processed = true;
      };
      return async () => {};
    });
    const subscriptions = vi.fn();
    transport.reconnect = vi.fn(async ({ restore = true } = {}) => {
      if (restore) {
        // The SDK waits for already queued batches before sending the cursor.
        await pending;
        subscriptions("t");
        await batch();
      }
    });
    await model.connections
      .rpc("A")
      .stream("core.thread.watch", { id: "t" }, {}, receive, vi.fn());
    const verified = Promise.withResolvers<typeof alice>();
    call.mockReturnValueOnce(verified.promise);
    let restoring!: Promise<void>;
    await act(async () => {
      restoring = model.reconnect("A");
      pending = batch();
    });
    expect(transport.reconnect).not.toHaveBeenCalled();
    expect(receive).not.toHaveBeenCalled();
    expect(processed).toBe(false);
    await act(async () => {
      verified.resolve(identity);
      await restoring;
      await pending;
    });
    expect(transport.reconnect).toHaveBeenCalledWith({
      restore: identity === alice,
    });
    expect(subscriptions).toHaveBeenCalledTimes(identity === alice ? 1 : 0);
    expect(receive).toHaveBeenCalledTimes(identity === alice ? 2 : 0);
  },
);

test("a verified early gap can reload history before the subscription ACK without accepting writes", async () => {
  const { mount, call } = fixture();
  const { model, login } = await mount();
  await login(alice);
  const transport = vi.mocked(createConnection).mock.results[0]
    .value as ReturnType<typeof createConnection>;
  const thread = createCoreClient(model.connections.rpc("A")).core.thread;
  const recovered = vi.fn();
  const rejected = vi.fn();
  transport.stream = async (_method, _params, _cursor, next) => {
    transport.reconnect = async () => {
      await next({
        subscription_id: "s",
        generation: "g",
        seq: BigInt(8),
        events: [],
        gap: true,
      });
    };
    return async () => {};
  };
  await thread.watch.stream(
    { id: "t" },
    {},
    async ({ gap }) => {
      if (!gap) return;
      await thread.send({ id: "t", text: "blocked" }).catch(rejected);
      const { run_id } = await thread.get({ id: "t" });
      recovered(await thread.history({ id: "t", run_id }));
    },
    vi.fn(),
  );
  call.mockClear();
  const verified = Promise.withResolvers<typeof alice>();
  call
    .mockReturnValueOnce(verified.promise)
    .mockResolvedValueOnce({ run_id: "g" })
    .mockResolvedValueOnce([]);
  let restoring!: Promise<void>;
  await act(async () => {
    restoring = model.reconnect("A");
  });
  await expect(thread.history({ id: "t" })).rejects.toThrow("unavailable");
  await act(async () => {
    verified.resolve(alice);
    await restoring;
  });
  expect(recovered).toHaveBeenCalledExactlyOnceWith([]);
  expect(rejected).toHaveBeenCalledOnce();
  expect(call.mock.calls.map(([method]) => method)).toEqual([
    "daemon.identity",
    "core.thread.get",
    "core.thread.history",
  ]);
});

test.each([alice, bob])(
  "a direct watch accepts early snapshots and terminal errors only for the verified owner $principal_id",
  async (identity) => {
    const { mount, watch, call, reconnect } = fixture();
    const { model, login } = await mount();
    await login(alice);
    const receive = vi.fn();
    const error = vi.fn();
    const client = createCoreClient(model.connections.rpc("A"));
    await client.core.thread.list.watch({}, receive, error);
    const [, , next, end] = watch.mock.lastCall!;
    const failure = new Error("watch ended");
    reconnect.mockImplementation(async () => {
      next(null);
      end(failure);
    });
    const verified = Promise.withResolvers<typeof alice>();
    call.mockReturnValueOnce(verified.promise);
    let restoring!: Promise<void>;
    await act(async () => {
      restoring = model.reconnect("A");
      next(null);
    });
    expect(receive).not.toHaveBeenCalled();
    await act(async () => {
      verified.resolve(identity);
      await restoring;
    });
    expect(receive).toHaveBeenCalledTimes(identity === alice ? 1 : 0);
    expect(error.mock.calls).toEqual(identity === alice ? [[failure]] : []);
  },
);

test.each(["before", "after"])(
  "a module monitor that fails %s ACK is replaced once after reconnect",
  async (when) => {
    const { mount, watch, refresh } = fixture();
    const { model, login } = await mount();
    const stop = vi.fn(async () => {});
    const failure = new Error("module watch ended");
    watch.mockImplementationOnce(async (_method, _params, _next, fail) => {
      if (when === "before") fail(failure);
      return stop;
    });
    await login(alice);
    const [, , stale, fail] = watch.mock.lastCall!;
    if (when === "after") act(() => fail(failure));
    await screen.findByLabelText("offline");
    await act(async () => model.reconnect("A"));
    await act(async () => model.reconnect("A"));
    expect(stop).toHaveBeenCalledOnce();
    expect(watch).toHaveBeenCalledTimes(2);
    const [, , changed] = watch.mock.lastCall!;
    refresh.mockClear();
    await act(async () => {
      stale(null);
      changed(null);
    });
    expect(refresh).toHaveBeenCalledOnce();
  },
);

test("attachments require Core 1.9 and remain bound to the verified operator", async () => {
  const { mount, call, refresh, getAttachments, uploadThreadAttachments } =
    fixture();
  const { login, model } = await mount();
  await login(alice);
  expect(getAttachments()).toBeUndefined();
  refresh.mockResolvedValue({ "x-tariboy-apis": { core: "1.9.0" } });
  await act(async () => model.reconnect("A"));
  const old = getAttachments()!;
  const signal = new AbortController().signal;
  const files = [new File(["ok"], "name")];
  const pending = Promise.withResolvers<unknown>();
  uploadThreadAttachments.mockReturnValue(pending.promise);
  const sent = old.upload("t", "/app", files, signal);
  expect(uploadThreadAttachments).toHaveBeenCalledWith(
    {
      ...alice,
      thread_id: "t",
      cwd: "/app",
      files: [{ name: "name", size: 2 }],
    },
    files,
    signal,
  );
  call.mockResolvedValue(bob);
  await act(async () => model.reconnect("A"));
  pending.resolve({});
  await expect(sent).rejects.toThrow();
  await expect(old.upload("t", "/app", files, signal)).rejects.toThrow();
  await expect(old.info("t", ["b"])).rejects.toThrow();
  expect(uploadThreadAttachments).toHaveBeenCalledTimes(1);
  call.mockResolvedValue({});
  await act(async () => model.reconnect("A"));
  expect(getAttachments()).toBeUndefined();
});

test("socket recovery keeps local edits through a failed identity check and stops on logout", async () => {
  const { mount, watch, call, reconnect, saved } = fixture();
  const { login, model } = await mount();
  await login(alice);
  type("work");
  vi.useFakeTimers();
  try {
    const fail = watch.mock.lastCall![3];
    act(() => fail(new Error("socket closed")));
    const input = screen.getByLabelText<HTMLInputElement>("offline");
    expect(input.value).toBe("work");
    fireEvent.change(input, { target: { value: "still editing" } });
    expect([...saved.values()]).toEqual(["still editing"]);
    call.mockRejectedValueOnce(new HttpError(503));
    await act(() => vi.advanceTimersByTimeAsync(1000));
    expect(call).toHaveBeenCalledTimes(2);
    expect(reconnect).not.toHaveBeenCalled();
    expect(input.value).toBe("still editing");
    await act(() => vi.advanceTimersByTimeAsync(2000));
    expect(value()).toBe("still editing");
    expect(reconnect).toHaveBeenCalledExactlyOnceWith({ restore: true });
    act(() => watch.mock.lastCall![3](new Error("socket closed")));
    await act(async () => model.disconnect("A"));
    await act(() => vi.advanceTimersByTimeAsync(60000));
    expect(call).toHaveBeenCalledTimes(3);
    expect(saved.size).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});

test("replacing a still-open socket after a failed catalog refresh stops backoff", async () => {
  const { mount, watch, refresh, reconnect } = fixture();
  const { login } = await mount();
  await login(alice);
  vi.useFakeTimers();
  try {
    refresh.mockRejectedValueOnce(new HttpError(503));
    act(() => watch.mock.lastCall![2](null));
    reconnect.mockImplementation(async () => {
      watch.mock.lastCall![3](new Error("Reconnecting"));
    });
    await act(() => vi.advanceTimersByTimeAsync(10000));
    expect(reconnect).toHaveBeenCalledOnce();
    expect(value()).toBe("");
  } finally {
    vi.useRealTimers();
  }
});
