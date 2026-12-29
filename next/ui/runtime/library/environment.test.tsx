import { useState } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import {
  useSlotContext,
  DataProvider,
  WorkspaceProvider,
  type DataHost,
} from "@tariboy/ui-sdk";
import { Composer, SendButton } from "@tariboy/design-system";
import { RpcError } from "@tariboy/client";
import type { AgentRow } from "../../features/threads/agents/activity";
import { AgentConversation } from "../../features/threads/agents/conversation";
import { Thread, InitialPrompt } from "../../features/threads/conversation";
import { Launch } from "../../features/threads/launch";
import { CreateThread } from "../../features/threads/create";
import { useEnvironment } from "../../features/threads/environment";
import { Suggestions } from "../../../modules/library/ui/src/environment";

HTMLDialogElement.prototype.showModal = function () {
  this.open = true;
};
HTMLDialogElement.prototype.close = function () {
  this.open = false;
};
afterEach(cleanup);

const entries = [
  ["team", "skill", "check"],
  ["my", "skill", "check"],
  ["my", "mcp", "browser"],
  ["my", "prompt", "review"],
].map(([source_id, kind, name]) => ({
  ref: { kind, path: name, source_id, revision: source_id + "1" },
  name,
  writable: false,
  status: "ready",
  ...(kind === "mcp" && { command: "bin/server" }),
}));
const thread = {
  id: "42",
  cwd: "/repo",
  harness: "codex",
  status: "new",
  updated_at: "",
  history: "supported",
};
const button = (name: RegExp | string) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
const click = (name: RegExp | string) => fireEvent.click(button(name));
const input = () => screen.getByLabelText<HTMLTextAreaElement>("Message");
function type(value: string, pos = value.length) {
  fireEvent.change(input(), {
    target: { value, selectionStart: pos, selectionEnd: pos },
  });
}
const key = (key: string) => fireEvent.keyDown(input(), { key });
function setup(mode = "editor", sample?: React.ReactNode) {
  const send = vi.fn();
  const show = vi.fn(async () => ({ entry: entries[3], body: "One\nTwo" }));
  const launch = vi.fn();
  const list = vi.fn();
  const resources = [...entries];
  const refresh = {
    disabled: false,
    activity: "",
    loading: false,
    inspecting: false,
  };
  const environment = {
    revision: "initial",
    state: "ready",
    lifetime: "thread",
    added: [] as typeof entries,
    native: [] as typeof entries,
  };
  const rpc = {
    watchThread: async () => async () => {},
    call: async (method: string, p: unknown) =>
      method === "core.thread.get"
        ? thread
        : method === "core.thread.send"
          ? send(p)
          : [],
  };
  const host = {
    servers: () => [
      { id: "A", name: "Studio A" },
      { id: "B", name: "Studio B" },
    ],
    connection: () => ({
      status: "connected",
      profileId: "p1",
      apis: { core: "1.13.0", library: "1.2.0" },
    }),
    rpc: () => rpc,
    threadAttachments: () => ({
      upload: async () => ({
        batch_id: "batch",
        suffix: "Files",
        expires_at: "2099-01-01",
      }),
      info: async () => ({ batches: [] }),
    }),
    usePreference: (
      _owner: string,
      key: string,
      initial: unknown,
      opts: { serverId: string },
    ) => {
      const [values, set] = useState<Record<string, unknown>>({});
      const id = key + opts.serverId;
      return [
        values[id] ?? initial,
        (v: unknown) =>
          set((s) => ({
            ...s,
            [id]: typeof v === "function" ? v(s[id] ?? initial) : v,
          })),
      ];
    },
    useRead: (
      { method }: { method: string },
      p: { name?: string },
      { serverId }: { serverId: string },
    ) => {
      if (!serverId) return {};
      switch (method) {
        case "core.image.inspect":
          return { data: { skills: ["included"], mcp: [] } };
        case "core.thread.environment":
          return refresh.loading ? { isLoading: true } : { data: environment };
        case "library.catalog.list":
          list(p);
          return {
            data: {
              entries: serverId === "A" ? resources : [],
              sources: [
                { id: "my", name: "My Library" },
                { id: "team", name: "Team" },
              ],
              issues: [],
            },
          };
        case "library.catalog.inspect":
          if (refresh.inspecting) return { isLoading: true };
          return { data: { entry: entries[2], args: ["--title", "A B"] } };
        case "core.harness.list":
          return {
            data: [{ Harness: "codex", Installed: true, Modes: ["session"] }],
          };
        case "core.harness.inspect":
          return {
            data: {
              Harness: p.name,
              Mode: "session",
              Installed: true,
              Fields: { permission_mode: { Values: ["ask"] } },
            },
          };
        default:
          return {};
      }
    },
    useWatches: (
      { method }: { method: string },
      params: { id: string },
      ids: string[],
    ) =>
      ids.map((id) => ({
        data: !id
          ? undefined
          : method === "core.thread.list" || method === "core.iteration.list"
            ? []
            : method === "core.iteration.get"
              ? activity.latest
              : mode === "fresh" || mode === "agent"
                ? { ...thread, id: params.id, agent: "developer" }
                : thread,
      })),
    useMutation: ({ method }: { method: string }) => ({
      mutate: async (p: unknown) => {
        if (method === "library.prompt.show") return show();
        if (method === "library.catalog.prepare")
          return (p as { ref: unknown }).ref;
        send(p);
        return thread;
      },
    }),
  } as unknown as DataHost;
  function App({ serverId }: { serverId: string }) {
    const [draft, setDraft] = useState("");

    const env = useEnvironment({
      serverId,
      threadId: "42",
      cwd: "/repo",
      harness: "codex",
      draft,
      setDraft,
      draftKey: "42",
      activity: refresh.activity,
    });
    return (
      <>
        {env.panel}
        <span hidden data-testid="raw-draft">
          {draft}
        </span>
        <Composer
          label="Message"
          value={draft}
          change={env.change}
          completion={env.completion}
          submit={() => env.prepare(send)}
          placeholder="Message"
        >
          <SendButton label="Send" />
        </Composer>
      </>
    );
  }
  function InitialThread() {
    const [consumed, setConsumed] = useState(false);
    const prompt = {
      text: mode === "initial" ? "Use $check" : "Check this",
      resources: {
        expected: [entries[0].ref],
        draft: JSON.stringify([
          {
            entry: entries[0],
            connected: true,
            start: mode === "initial" ? 4 : undefined,
          },
        ]),
      },
      consumed: () => setConsumed(true),
    };
    return (
      <InitialPrompt.Provider value={consumed ? undefined : prompt}>
        <Thread />
      </InitialPrompt.Provider>
    );
  }
  const activity: Pick<AgentRow["value"], "latest"> = {};
  const view = (serverId = "A") => (
    <WorkspaceProvider
      value={{
        workspace: {
          workspaceId: "demo",
          screen: "core.thread",
          serverId,
          params: { id: "42" },
        },
        navigation: { open: vi.fn(), href: () => "#" },
        slot: (name) =>
          name === "composer.suggestions" && !refresh.disabled ? (
            mode === "sample" ? (
              serverId === "A" ? (
                sample
              ) : null
            ) : (
              <Suggestions />
            )
          ) : null,
      }}
    >
      <DataProvider value={host}>
        {mode === "agent" || mode === "fresh" ? (
          <AgentConversation
            row={{
              serverId,
              stale: false,
              value: {
                ...activity,
                agent: {
                  name: "developer",
                  image: "team",
                  digest: "digest",
                  running: false,
                  harness: "codex",
                  current_thread_id: "42",
                  session_policy: mode === "fresh" ? "fresh" : "persistent",
                },
              },
            }}
          />
        ) : mode === "launch" ? (
          <Launch
            projects={["/repo", "/other"].map((cwd) => ({
              serverId,
              server: "Studio A",
              cwd,
            }))}
            launch={launch}
            loading={false}
            errors={[]}
          />
        ) : mode === "registration" ? (
          <CreateThread />
        ) : mode === "initial" || mode === "initial-panel" ? (
          <InitialThread />
        ) : mode === "thread" ? (
          <Thread />
        ) : (
          <App serverId={serverId} />
        )}
      </DataProvider>
    </WorkspaceProvider>
  );
  const app = render(view());
  return {
    resources,
    show,
    refresh,
    launch,
    activity,
    list,
    send,
    environment,
    update: (s?: string) => app.rerender(view(s)),
  };
}
test("a caret selection preserves the suffix and the selected source, duplicate mentions count once", async () => {
  const { send } = setup();
  type("please $ch next", 10);
  key("ArrowDown");
  key("Enter");
  expect(input().value).toBe("please $check next");
  type("please $check next $ch");
  key("ArrowDown");
  key("Enter");
  click("Send");
  await waitFor(() => expect(send).toHaveBeenCalled());
  const [change] = send.mock.calls[0];
  expect(change.add).toHaveLength(1);
  expect(change).toEqual({ revision: "initial", add: [entries[1].ref] });
  type("please next");
  click("Send");
  expect(send).toHaveBeenLastCalledWith(undefined);
});
test("composition, Escape, cancellation and server changes never grant MCP consent", async () => {
  const { send, update } = setup();
  type("$br");
  fireEvent.keyDown(input(), { key: "Enter", isComposing: true });
  expect(input().value).toBe("$br");
  key("Escape");
  expect(screen.queryByRole("listbox")).toBeNull();
  type("$bro");
  key("Enter");
  click("Send");
  expect(screen.getByText(/bin\/server/).textContent).toContain(
    '["--title","A B"]',
  );
  expect(screen.getByText("Revision my1")).toBeTruthy();
  click("Cancel");
  expect(send).not.toHaveBeenCalled();
  click("Send");
  update("B");
  expect(screen.queryByRole("dialog")).toBeNull();
  update();
  click("Send");
  click("Allow and send");
  await waitFor(() => expect(send).toHaveBeenCalled());
  expect(send).toHaveBeenCalledWith({
    revision: "initial",
    add: [entries[2].ref],
    approved_mcp: [entries[2].ref],
  });
});
test("MCP review survives a thread timestamp refresh but waits for the same environment", async () => {
  const { refresh, update, send } = setup();
  refresh.inspecting = true;
  click(/MCP/);
  click(/browser.*Connect/);
  expect(screen.getByText("Checking command…")).toBeTruthy();
  refresh.activity = "later";
  refresh.loading = true;
  update();
  expect(screen.getByRole("dialog", { name: "Connect browser?" })).toBeTruthy();
  refresh.inspecting = false;
  update();
  expect(screen.getByText("Revision my1")).toBeTruthy();
  expect(button("Allow and connect").disabled).toBe(true);
  refresh.loading = false;
  update();
  expect(send).not.toHaveBeenCalled();
  click("Allow and connect");
  await waitFor(() => expect(send).toHaveBeenCalled());
  expect(send).toHaveBeenCalledTimes(1);
  expect(send).toHaveBeenCalledWith({
    id: "42",
    environment: {
      revision: "initial",
      add: [entries[2].ref],
      approved_mcp: [entries[2].ref],
    },
  });
});
test.each(["revision", "state", "connected resources", "catalog", "draft"])(
  "MCP review expires after a change to the %s",
  (change) => {
    const { environment, resources, update, send } = setup();
    click(/MCP/);
    click(/browser.*Connect/);
    expect(screen.getByText("Revision my1")).toBeTruthy();
    if (change === "draft") type("New message");
    if (change === "revision") environment.revision = "later";
    if (change === "state") environment.state = "wait";
    if (change === "connected resources") environment.added = [entries[0]];
    if (change === "catalog")
      resources[2] = {
        ...entries[2],
        ref: { ...entries[2].ref, revision: "v2" },
      };
    update();
    expect(
      screen.queryByRole("dialog", { name: "Connect browser?" }),
    ).toBeNull();
    expect(send).not.toHaveBeenCalled();
  },
);
test("connected entries precede catalog matches, only additions can be disconnected", () => {
  const { send, environment, update } = setup();
  environment.added = [entries[1]];
  update();
  type("$ch");
  expect(screen.getAllByRole("option")[0].textContent).toContain("My Library");
  key("Enter");
  click("Send");
  expect(send).toHaveBeenCalledWith({ expected: [entries[1].ref] });
  click(/Skills/);
  click(/check.*Disconnect/);
  expect(send).toHaveBeenCalledWith({
    id: "42",
    environment: { revision: "initial", remove: [entries[1].ref] },
  });
});
test.each(["launch", "agent"])(
  "%s carries the selected skill with the first manual prompt",
  async (mode) => {
    const { send } = setup(mode);
    await waitFor(() => expect(input().disabled).toBe(false));
    type("use $ch");
    key("Enter");
    click(mode === "agent" ? "Send" : "Start thread and send");
    await waitFor(() =>
      expect(send).toHaveBeenCalledWith(
        expect.objectContaining({
          environment: {
            add: [entries[0].ref],
            ...(mode === "agent" && { revision: "initial" }),
          },
        }),
      ),
    );
  },
);
test("registration can connect without a message", async () => {
  const { send } = setup("registration");
  fireEvent.change(screen.getByLabelText("Directory"), {
    target: { value: "/repo" },
  });
  click(/Skills/);
  click(/check.*Team.*Add/);
  click("Close");
  await waitFor(() => expect(button("Create thread").disabled).toBe(false));
  click("Create thread");
  await waitFor(() =>
    expect(send).toHaveBeenCalledWith(
      expect.objectContaining({ environment: { add: [entries[0].ref] } }),
    ),
  );
});
test("a rejected send retains files, text and additions without automatic retry", async () => {
  const { send } = setup("thread");
  send.mockRejectedValueOnce(new RpcError(-32602, "revision changed"));
  await waitFor(() => expect(button("Attach files")).toBeTruthy());
  fireEvent.change(screen.getByLabelText("Choose files"), {
    target: { files: [new File([], "one.txt")] },
  });
  type("$ch");
  key("Enter");
  await waitFor(() => expect(button("Send").disabled).toBe(false));
  click("Send");
  await screen.findByText(/revision changed/);
  expect(send).toHaveBeenCalledTimes(1);
  expect(send.mock.calls[0][0]).toMatchObject({
    attachment_batch_id: "batch",
    environment: { revision: "initial", add: [entries[0].ref] },
  });
  expect(input().value.trim()).toBe("$check");
  expect(button("Remove one.txt")).toBeTruthy();
});
test("an active request keeps changes in the draft until a manual send", async () => {
  const { send, environment, update } = setup();
  environment.state = "wait";
  update();
  type("See $ch");
  key("Enter");
  click("Send");
  expect(send).not.toHaveBeenCalled();
  expect(screen.getByText(/manually after the current turn/)).toBeTruthy();
  environment.state = "ready";
  update();
  expect(send).not.toHaveBeenCalled();
  type("Please " + input().value);
  click("Send");
  await waitFor(() => expect(send).toHaveBeenCalled());
  expect(send).toHaveBeenLastCalledWith({
    revision: "initial",
    add: [entries[0].ref],
  });
  type("");
  click("Send");
  expect(send).toHaveBeenLastCalledWith(undefined);
});
test("editing around a mention does not reopen its menu or swap the source", async () => {
  const { send } = setup();
  type("See $ch next", 7);
  key("ArrowDown");
  key("Enter");
  fireEvent.select(input(), {
    target: { selectionStart: 10, selectionEnd: 10 },
  });
  expect(screen.queryByRole("listbox")).toBeNull();
  key("Enter");
  await waitFor(() => expect(send).toHaveBeenCalled());
  expect(send).toHaveBeenCalledWith({
    revision: "initial",
    add: [entries[1].ref],
  });
});
test("an unresolved name collision blocks Enter until the operator changes the draft", () => {
  const { send, environment, update } = setup();
  environment.added = [entries[0]];
  update();
  type("$ch");
  key("ArrowDown");
  key("Enter");
  click("Send");
  expect(send).not.toHaveBeenCalled();
  expect(screen.getByRole("alert").textContent).toContain(
    "Rename a local copy",
  );
});

test("an idle composer does not scan Stores and a changed revision blocks submission", () => {
  const { send, list, resources, update } = setup();
  type("Plain text");
  expect(list).not.toHaveBeenCalled();
  type("Check $ch");
  key("Enter");
  resources[0] = { ...entries[0], ref: { ...entries[0].ref, revision: "v2" } };
  update();
  click("Send");
  expect(send).not.toHaveBeenCalled();
  expect(screen.getByRole("alert").textContent).toContain(
    "changed or is unavailable",
  );
});
test("Fresh uses only the pinned image and the requested additions for one manual run", async () => {
  const { send, environment, update } = setup("fresh");
  environment.added = [entries[2]];
  update();
  click(/Skills/);
  expect(button(/included.*Included/).disabled).toBe(true);
  click(/check.*Team.*Add/);
  click("Close");
  click("Run saved instructions");
  await waitFor(() => expect(send).toHaveBeenCalled());
  expect(send).toHaveBeenCalledWith({
    name: "developer",
    prompt: "",
    environment: { add: [entries[0].ref] },
  });
});

test("a sentence-ending period preserves the chosen reference", async () => {
  const { send } = setup();
  type("Run $ch");
  key("ArrowDown");
  key("Enter");
  type("Run $check");
  type("Run $check.");
  expect(screen.queryByRole("listbox")).toBeNull();
  key("Enter");
  await waitFor(() => expect(send).toHaveBeenCalled());
  expect(send).toHaveBeenCalledWith({
    revision: "initial",
    add: [entries[1].ref],
  });
});

test("switching CWD cannot replace a mentioned native skill with its namesake", async () => {
  const { send, resources } = setup("launch");
  const native = (cwd: string) => ({
    ...entries[0],
    ref: { ...entries[0].ref, source_id: "cwd:" + cwd },
  });
  resources.unshift(native("repo"));
  await waitFor(() => expect(input().disabled).toBe(false));
  type("Use $ch");
  key("Enter");
  expect(input().value).toBe("Use $check ");
  resources[0] = native("other");
  click(/other/);
  click("Start thread and send");
  expect(send).not.toHaveBeenCalled();
  expect(screen.getByRole("alert").textContent).toContain(
    "no longer connected",
  );
  fireEvent.select(input(), {
    target: { selectionStart: 7, selectionEnd: 7 },
  });
  key("Enter");
  click("Start thread and send");
  await waitFor(() => expect(send).toHaveBeenCalledTimes(1));
  expect(send.mock.calls[0][0].cwd).toBe("/other");
  expect(send.mock.calls[0][0].environment).toEqual({
    expected: [resources[0].ref],
  });
});

test("a disconnected mention cannot silently reconnect from the catalog", () => {
  const { send, environment, update } = setup();
  environment.added = [entries[1]];
  update();
  type("Run $ch");
  key("Enter");
  environment.added = [];
  update();
  click("Send");
  expect(send).not.toHaveBeenCalled();
  expect(screen.getByRole("alert").textContent).toContain(
    "no longer connected",
  );
  type("Run");
  click("Send");
  expect(send).toHaveBeenCalledWith(undefined);
});

test("sending an already connected mention clears its range with the draft", async () => {
  const { send, environment, update } = setup("thread");
  environment.added = [entries[1]];
  update();
  send.mockImplementation((p) => p);
  await waitFor(() => expect(button("Attach files")).toBeTruthy());
  type("Run $ch");
  key("Enter");
  await waitFor(() => expect(button("Send").disabled).toBe(false));
  click("Send");
  await waitFor(() => expect(input().value).toBe(""));
  expect(send.mock.calls[0][0].environment).toEqual({
    expected: [entries[1].ref],
  });
  expect(screen.queryByText("Clear invalid selection")).toBeNull();
  type("Next");
  expect(button("Send").disabled).toBe(false);
});

test.each([true, false])(
  "a rejected connected mention retains its selection and requires review (files: %s)",
  async (files) => {
    const { send, environment, update } = setup("thread");
    environment.added = [entries[1]];
    update();
    const pending = Promise.withResolvers<never>();
    send.mockReturnValueOnce(pending.promise);
    await waitFor(() => expect(button("Attach files")).toBeTruthy());
    if (files)
      fireEvent.change(screen.getByLabelText("Choose files"), {
        target: { files: [new File([], "trace.txt")] },
      });
    type("Run $ch");
    key("Enter");
    await waitFor(() => expect(button("Send").disabled).toBe(false));
    click("Send");
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1));
    expect(send.mock.calls[0][0].environment).toEqual({
      expected: [entries[1].ref],
    });
    if (files) expect(send.mock.calls[0][0].attachment_batch_id).toBe("batch");
    pending.reject(new RpcError(-32000, "Session busy"));
    await screen.findByText(/Session busy/);
    expect(input().value).toBe("Run $check ");
    if (files) expect(button("Remove trace.txt")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
    environment.added = [];
    update();
    click("Dismiss");
    expect(screen.getByText(/no longer connected/)).toBeTruthy();
    expect(button("Send").disabled).toBe(true);
    key("Enter");
    expect(send).toHaveBeenCalledTimes(1);
  },
);

test("Fresh keeps a manual draft across an automatic run and guards the pinned image", async () => {
  const { activity, update, send } = setup("fresh");
  type("Use $inc");
  key("Enter");
  type(input().value + "$ch");
  key("Enter");
  activity.latest = {
    id: "new",
    thread_id: "auto",
    status: "running",
    execution_mode: "exec",
    started_at: "",
    agent: "developer",
    digest: "digest",
    trigger: "interval",
    exit_code: 0,
  };
  update();
  activity.latest = { ...activity.latest, status: "completed" };
  update();
  expect(input().value).toBe("Use $included $check ");
  click("Send");
  await waitFor(() => expect(send).toHaveBeenCalled());
  expect(send).toHaveBeenCalledWith({
    name: "developer",
    prompt: "Use $included $check",
    environment: {
      add: [entries[0].ref],
      expected: [
        {
          kind: "skill",
          source_id: "images",
          path: "skills/included",
          revision: "digest",
        },
      ],
    },
  });
});
test("persistent manual starts assert cached connected mentions", () => {
  const { environment, update, send } = setup("agent");
  environment.added = [entries[1]];
  update();
  type("Use $ch");
  key("Enter");
  click("Send");
  expect(send).toHaveBeenCalledWith({
    name: "developer",
    prompt: "Use $check",
    expected_thread_id: "42",
    environment: { expected: [entries[1].ref] },
  });
});
test("thread image keeps the selected revision across a refetch", () => {
  const { environment, update, send } = setup();
  environment.added = [entries[1]];
  update();
  click(/Create image/);
  environment.added = structuredClone(environment.added);
  update();
  const box = screen.getByLabelText<HTMLInputElement>("check · My Library");
  expect(box.checked).toBe(true);
  fireEvent.click(box);
  fireEvent.change(screen.getByLabelText("Image name"), {
    target: { value: "sample" },
  });
  click("Review image source");
  expect(send).toHaveBeenCalledWith(expect.objectContaining({ resources: [] }));
});

test("first messages retain the selection after thread creation", async () => {
  const { launch } = setup("launch");
  await waitFor(() => expect(input().disabled).toBe(false));
  type("  Use $ch");
  key("Enter");
  click("Start thread and send");
  await waitFor(() =>
    expect(launch).toHaveBeenCalledWith(
      "A",
      "42",
      "Use $check",
      undefined,
      expect.objectContaining({
        expected: [{ ...entries[0].ref, source_id: "module:library:team" }],
      }),
    ),
  );
  expect(JSON.parse(launch.mock.calls[0][4].draft)).toEqual([
    expect.objectContaining({ start: 4, connected: true }),
  ]);
});
test("a first send checks its selection even after a successful create", async () => {
  const { send } = setup("initial");
  send.mockRejectedValueOnce(
    new RpcError(-32000, "selected resource is no longer connected", {
      error: { code: "library.rejected" },
    }),
  );
  await waitFor(() =>
    expect(send).toHaveBeenCalledWith(
      expect.objectContaining({ environment: { expected: [entries[0].ref] } }),
    ),
  );
  await waitFor(() => expect(input().value).toBe("Use $check"));
  expect(screen.getByText(/is no longer connected. Remove/)).toBeTruthy();
});

test("a failed first send keeps a disconnected panel selection until explicitly removed", async () => {
  const { send } = setup("initial-panel");
  send.mockRejectedValueOnce(new RpcError(-32000, "Session busy"));
  await waitFor(() => expect(input().value).toBe("Check this"));
  await screen.findByText(/no longer connected.*Skills/);
  click("Dismiss");
  expect(button("Send").disabled).toBe(true);
  type("Check this too");
  expect(button("Send").disabled).toBe(true);
  click("Remove check from draft");
  expect(button("Send").disabled).toBe(false);
  expect(input().value).toBe("Check this too");
  expect(send).toHaveBeenCalledTimes(1);
});

test("insert only the prompt body at the Unicode caret without sending", async () => {
  const { send } = setup();
  type("До 🙂 $p/re после", "До 🙂 $p/re".length);
  key("Enter");
  await waitFor(() => expect(input().value).toBe("До 🙂 One\nTwo после"));
  expect(send).not.toHaveBeenCalled();
});

test.each([
  ["$skills/ch", "check"],
  ["$s/", "check"],
  ["$prompts/re", "review"],
  ["$p/", "review"],
  ["$mcp/br", "browser"],
  ["$m/", "browser"],
])("%s narrows results to one kind", (value, expected) => {
  setup();
  type(value);
  const rows = screen.getAllByRole("option");
  expect(rows.every((r) => r.textContent?.includes(expected))).toBe(true);
});
test("Tab expands a filter, empty matches never send and Escape preserves the draft", () => {
  const { send } = setup();
  type("$p");
  expect(screen.getByRole("option", { name: /Prompts/ }).textContent).toContain(
    "$p/",
  );
  key("Tab");
  expect(input().value).toBe("$prompts/");
  type("$prompts/missing");
  key("Enter");
  expect(send).not.toHaveBeenCalled();
  key("Escape");
  expect(screen.queryByRole("status")).toBeNull();
  expect(input().value).toBe("$prompts/missing");
});
test.each(["draft", "server", "revision"])(
  "ignore stale prompt after changing %s",
  async (what) => {
    const { update, show } = setup();
    const result = Promise.withResolvers<{
      entry: (typeof entries)[number];
      body: string;
    }>();
    show.mockReturnValueOnce(result.promise);
    type("$p/re");
    key("Enter");
    expect(show).toHaveBeenCalledOnce();
    if (what === "draft") type("Different");
    if (what === "server") update("B");
    await act(async () =>
      result.resolve({
        entry: what === "revision" ? entries[0] : entries[3],
        body: "Late",
      }),
    );
    expect(input().value).toBe(what === "draft" ? "Different" : "$p/re");
    if (what === "revision")
      expect(screen.getByRole("alert").textContent).toContain("changed");
  },
);

test("an independent composer widget can edit the host draft and unmount", () => {
  function Sample() {
    const { draft, setDraft } = useSlotContext("composer.suggestions");
    return <button onClick={() => setDraft(draft + "!")}>Append</button>;
  }
  const { send, update } = setup("sample", <Sample />);
  type("Hello");
  click("Append");
  expect(input().value).toBe("Hello!");
  update("B");
  expect(screen.queryByText("Append")).toBeNull();
  type("Independent");
  click("Send");
  expect(send).toHaveBeenCalledOnce();
});

test("Windows line breaks preserve caret offsets for repeated prompt insertion", async () => {
  const { show } = setup();
  show.mockResolvedValue({ entry: entries[3], body: "One\r\nTwo" });
  type("$p/re next", 5);
  key("Enter");
  await waitFor(() => expect(input().value).toBe("One\nTwo next"));
  expect(screen.getByTestId("raw-draft").textContent).toBe("One\nTwo next");
  type("One\nTwo $p/re next", 13);
  key("Enter");
  await waitFor(() => expect(input().value).toBe("One\nTwo One\nTwo next"));
});

test("losing the resource widget requires explicitly discarding the selection", () => {
  const { refresh, send, update } = setup();
  type("$ch");
  key("Enter");
  refresh.disabled = true;
  update();
  click("Send");
  expect(send).not.toHaveBeenCalled();
  click("Discard selection");
  click("Send");
  expect(send).toHaveBeenCalledOnce();
  refresh.disabled = false;
  update();
  expect(screen.queryByRole("alert")).toBeNull();
});

const docs = {
  name: "docs",
  status: "native",
  writable: false,
  ref: {
    kind: "mcp",
    source_id: "native:profile",
    path: "docs",
    revision: "v1",
  },
};
test("native MCP mentions guard the thread without preparing a command", () => {
  const { environment, send, resources } = setup();
  environment.native.push(docs);
  resources.push(docs);
  type("$m/doc");
  key("Enter");
  click("Send");
  expect(send).toHaveBeenCalledWith({ expected: [docs.ref] });
});
test("native MCP switches affect the current revision and hide unavailable mentions", () => {
  const { environment, send, resources, update } = setup();
  environment.native.push(docs);
  resources.push(docs);
  update();
  click(/^MCP/);
  click(/docs.*Disable/);
  expect(send).toHaveBeenCalledWith({
    id: "42",
    environment: { revision: "initial", remove: [docs.ref] },
  });
  environment.native[0] = { ...docs, status: "muted" };
  update();
  click(/docs.*Enable/);
  expect(send).toHaveBeenCalledWith({
    id: "42",
    environment: { revision: "initial", add: [docs.ref] },
  });
});
test.each(["disabled", "unverified", "muted"])(
  "no %s native MCP suggestions",
  (status) => {
    const { environment, resources } = setup();
    environment.native.push({ ...docs, status });
    resources.push(docs);
    type("$m/doc");
    expect(screen.queryByRole("option")).toBeNull();
  },
);
test("a new thread can exclude a native MCP before first launch", async () => {
  const { resources, send, update } = setup("launch");
  resources.push(docs);
  update();
  await waitFor(() => expect(input().disabled).toBe(false));
  click(/^MCP/);
  click(/docs.*Disable/);
  click(/Close/);
  type("hi");
  click("Start thread and send");
  await waitFor(() =>
    expect(send).toHaveBeenCalledWith(
      expect.objectContaining({ environment: { remove: [docs.ref] } }),
    ),
  );
});
test.each(["browser", "tb_browser"])(
  "Store MCP uses its harness name alongside native %s",
  (name) => {
    const { environment, update } = setup();
    environment.native.push({
      ...docs,
      name,
      ref: { ...docs.ref, path: name },
    });
    update();
    click(/^MCP/);
    click(/browser.*Connect/);
    if (name === "browser") expect(button("Allow and connect")).toBeTruthy();
    else
      expect(screen.getByRole("alert").textContent).toContain(
        "already included",
      );
  },
);
