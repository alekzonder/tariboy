import { useState, type ReactNode } from "react";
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
  DataProvider,
  WorkspaceProvider,
  type DataHost,
} from "@tariboy/ui-sdk";
import type { CoreThreadCreateParams } from "@tariboy/core-client";
import { CreateThread } from "./create";
import { Launch } from "./launch";
import { SessionSettings } from "./session";

afterEach(cleanup);

const project = { server: "Studio", serverId: "A", cwd: "/project" };
const thread = {
  id: "42",
  harness: "local",
  cwd: project.cwd,
  permission_mode: "ask",
  status: "new",
  history: "",
  resume: "",
  created_at: "",
  updated_at: "",
};

function setup(node: ReactNode, saved = new Map<string, unknown>()) {
  const mutate = vi
    .fn<(params: CoreThreadCreateParams) => Promise<{ id: string }>>()
    .mockResolvedValue({ id: "42" });
  const inspect = vi.fn(
    ({ name, model, cwd }: { name: string; model?: string; cwd?: string }) => ({
      Harness: cwd === "/stale" ? "local" : name,
      Mode: "session",
      Installed: true,
      RequiresProxyModel: cwd === "/explicit",
      Fields: {
        model: {
          Values: ["standard"],
          Default:
            cwd === "/explicit" && model !== "standard"
              ? ""
              : cwd === "/defaults"
                ? "standard"
                : "native",
        },
        effort:
          cwd === "/explicit"
            ? { Support: "supported", Values: ["low"] }
            : { Values: ["high"] },
        permission_mode: {
          Values:
            cwd === "/restricted"
              ? ["ask"]
              : name === "local" && !model
                ? ["ask", "read-only"]
                : ["full-access"],
        },
      },
    }),
  );
  let restore: (value: unknown) => void;
  const host = {
    servers: () => [
      { id: "A", name: "Studio", mode: "local", url: "http://localhost" },
    ],
    threadAttachments: () => ({ upload: vi.fn(), info: vi.fn() }),
    connection: () => ({ status: "connected", apis: {}, profileId: "first" }),
    usePreference: (_owner: string, key: string, initial: unknown) => {
      const [value, set] = useState(saved.get(key) ?? initial);
      if (key === "newThreadSettings/v1") restore = set;
      return [
        value,
        (action: unknown) => {
          const next =
            typeof action === "function"
              ? action(saved.get(key) ?? initial)
              : action;
          saved.set(key, next);
          set(next);
        },
      ];
    },
    useRead: (
      { method }: { method: string },
      params: Parameters<typeof inspect>[0],
      target: { serverId: string },
    ) => {
      if (!target.serverId) return { isLoading: false, error: null };
      if (params.model === "pending") return { isLoading: true, error: null };
      if (params.model === "invalid")
        return {
          data: undefined,
          error: new Error("Invalid model"),
          isLoading: false,
        };
      return {
        data:
          method === "core.harness.list"
            ? [
                { Harness: "absent", Installed: false, Modes: ["session"] },
                { Harness: "exec", Installed: true, Modes: ["exec"] },
                ...["local", "remote"].map((Harness) => ({
                  Harness,
                  Installed: true,
                  Modes: ["session"],
                })),
              ]
            : inspect(params),
        error: null,
        isLoading: params.cwd === "/pending",
      };
    },
    useMutation: () => ({ mutate, isPending: false, error: null }),
  } as unknown as DataHost;
  render(
    <WorkspaceProvider
      value={{
        workspace: {
          workspaceId: "default",
          screen: "core.newThread",
          params: {},
        },
        navigation: { href: () => "#", open: vi.fn() },
        slot: () => null,
      }}
    >
      <DataProvider value={host}>{node}</DataProvider>
    </WorkspaceProvider>,
  );
  return {
    mutate,
    inspect,
    restore: (value: unknown) => act(() => restore(value)),
  };
}

const button = (name: string | RegExp) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
function choose(label: string, name: string) {
  fireEvent.click(button(new RegExp("^" + label + ":")));
  fireEvent.click(screen.getByRole("option", { name }));
}

test("launch inspects only installed session harnesses and never assumes elevated access", async () => {
  const launch = vi.fn();
  const { mutate, inspect } = setup(
    <Launch projects={[project]} launch={launch} errors={[]} loading={false} />,
  );
  const create = () => button("Create empty thread");
  await waitFor(() => expect(create().disabled).toBe(false));
  expect(inspect).toHaveBeenLastCalledWith({
    name: "local",
    cwd: project.cwd,
    mode: "session",
    model: "",
  });
  choose("Effort", "High");
  choose("Model", "standard");
  await waitFor(() =>
    expect(inspect).toHaveBeenLastCalledWith(
      expect.objectContaining({ model: "standard" }),
    ),
  );
  expect(create().disabled).toBe(true);
  choose("Permissions", "Full access");
  expect(create().disabled).toBe(false);
  choose("Harness", "Remote");
  await waitFor(() =>
    expect(inspect).toHaveBeenLastCalledWith(
      expect.objectContaining({ name: "remote", model: "" }),
    ),
  );
  expect(create().disabled).toBe(true);
  choose("Permissions", "Full access");
  fireEvent.click(create());
  await waitFor(() => expect(launch).toHaveBeenCalledWith("A", "42", ""));
  expect(mutate).toHaveBeenCalledWith({
    harness: "remote",
    cwd: project.cwd,
    permission_mode: "full-access",
  });
});

test("loaded sessions cannot edit or unload during a turn", () => {
  const { inspect } = setup(
    <SessionSettings
      thread={{
        ...thread,
        run_id: "run",
        request_id: "turn",
        session_id: "session",
      }}
      serverId="A"
      server="Studio"
      close={vi.fn()}
    />,
  );
  expect(button("Unload session").disabled).toBe(true);
  expect(button(/^Harness:/).disabled).toBe(true);
  expect(button(/^Model:/).disabled).toBe(true);
  expect(inspect).not.toHaveBeenCalled();
});

test("custom settings remain editable after a model inspection fails", async () => {
  const { mutate } = setup(
    <Launch
      projects={[project]}
      launch={vi.fn()}
      errors={[]}
      loading={false}
    />,
  );
  custom("Model", "invalid");
  expect(screen.getByText("Invalid model")).toBeTruthy();
  expect(button("Create empty thread").disabled).toBe(true);
  custom("Model", "custom-v2");
  custom("Effort", "tuned");
  choose("Permissions", "Full access");
  fireEvent.click(button("Create empty thread"));
  await waitFor(() =>
    expect(mutate).toHaveBeenCalledWith(
      expect.objectContaining({ model: "custom-v2", effort: "tuned" }),
    ),
  );
});

test("resumed sessions lock the project and harness and save only changed fields", async () => {
  const close = vi.fn();
  const { mutate } = setup(
    <SessionSettings
      thread={{ ...thread, session_id: "session" }}
      serverId="A"
      server="Studio"
      close={close}
    />,
  );
  expect(screen.queryByLabelText("Directory")).toBeNull();
  expect(button(/^Harness:/).disabled).toBe(true);
  expect(button("Save changes").disabled).toBe(true);
  await waitFor(() => expect(button(/^Effort:/).disabled).toBe(false));
  choose("Effort", "High");
  fireEvent.click(button("Save changes"));
  await waitFor(() => expect(close).toHaveBeenCalledOnce());
  expect(mutate).toHaveBeenCalledWith({ id: "42", effort: "high" });
});

function custom(label: string, value: string, key = "Enter") {
  fireEvent.click(button(new RegExp("^" + label + ":")));
  const filter = screen.getByLabelText("Filter " + label.toLowerCase());
  fireEvent.change(filter, { target: { value } });
  fireEvent.keyDown(filter, { key });
}
const projects = [
  project,
  ...["/other", "/restricted", "/stale", "/pending"].map((cwd) => ({
    ...project,
    cwd,
  })),
];
const launchForm = (
  <Launch projects={projects} launch={vi.fn()} errors={[]} loading={false} />
);
const key = "newThreadSettings/v1";
const remote = {
  model: "custom-v2",
  effort: "high",
  permission_mode: "full-access",
};
function preferences(lastHarness = "remote") {
  return new Map<string, unknown>([
    [
      key,
      JSON.stringify({ lastHarness, harnesses: { [lastHarness]: remote } }),
    ],
  ]);
}
const input = (label: string) => screen.getByLabelText<HTMLInputElement>(label);
function change(label: string, value: string) {
  fireEvent.change(input(label), { target: { value } });
}
async function ready() {
  await waitFor(() => expect(input("Permissions").disabled).toBe(false));
}

test("restores accepted choices after discard and rejection", () => {
  const saved = new Map<string, unknown>();
  const first = setup(launchForm, saved);
  choose("Permissions", "Read only");
  choose("Harness", "Remote");
  custom("Model", "custom-v2");
  choose("Effort", "High");
  choose("Permissions", "Full access");
  choose("Harness", "Local");
  expect(button(/^Permissions:/).textContent).toContain("Read only");
  choose("Harness", "Remote");
  expect(button(/^Permissions:/).textContent).toContain("Full access");
  expect(first.mutate).not.toHaveBeenCalled();
  cleanup();
  const { mutate } = setup(launchForm, saved);
  expect(button(/^Harness:/).textContent).toContain("Remote");
  fireEvent.click(button(/\/other/));
  expect(button(/^Permissions:/).textContent).toContain("Full access");
  mutate.mockRejectedValueOnce(new Error("Rejected"));
  fireEvent.click(button("Create empty thread"));
  expect(mutate).toHaveBeenCalledWith({
    cwd: "/other",
    harness: "remote",
    ...remote,
  });
  cleanup();
  setup(launchForm, saved);
  expect(button(/^Model:/).textContent).toContain(remote.model);
  expect(button(/^Effort:/).textContent).toContain("High");
});

test("cancel model and clear effort on reopening", () => {
  const saved = preferences();
  setup(launchForm, saved);
  custom("Model", "discard", "Escape");
  choose("Effort", "Effort");
  cleanup();
  const { mutate } = setup(launchForm, saved);
  fireEvent.click(button("Create empty thread"));
  expect(mutate.mock.calls.at(-1)?.[0]).toMatchObject({ model: remote.model });
  expect(mutate.mock.calls.at(-1)?.[0]).not.toHaveProperty("effort");
});

test("registered form shares accepted choices across discard, directory changes and rejection", async () => {
  const saved = new Map<string, unknown>();
  const first = setup(<CreateThread />, saved);
  change("Directory", "/project");
  await ready();
  change("Permissions", "read-only");
  change("Harness", "remote");
  await ready();
  change("Model", remote.model);
  fireEvent.keyDown(input("Model"), { key: "Enter" });
  change("Effort", "high");
  await ready();
  change("Permissions", "full-access");
  change("Harness", "local");
  await ready();
  expect(input("Permissions").value).toBe("read-only");
  change("Harness", "remote");
  expect(first.mutate).not.toHaveBeenCalled();
  cleanup();
  const { mutate } = setup(<CreateThread />, saved);
  expect(input("Harness").value).toBe("remote");
  change("Directory", "/other");
  await ready();
  expect(input("Permissions").value).toBe("full-access");
  mutate.mockRejectedValueOnce(new Error("Rejected"));
  fireEvent.click(button("Create thread"));
  await screen.findByText("Rejected");
  expect(mutate).toHaveBeenCalledWith({
    cwd: "/other",
    harness: "remote",
    ...remote,
  });
  cleanup();
  setup(launchForm, saved);
  expect(button(/^Effort:/).textContent).toContain("High");
});

test("registered form cancels intermediate input and commits clears on blur", async () => {
  const saved = preferences();
  const first = setup(<CreateThread />, saved);
  change("Directory", "/project");
  await ready();
  change("Model", "uncommitted");
  expect(button("Create thread").disabled).toBe(true);
  fireEvent.submit(input("Model").form!);
  expect(first.mutate).not.toHaveBeenCalled();
  fireEvent.keyDown(input("Model"), { key: "Escape" });
  change("Effort", "");
  fireEvent.blur(input("Effort"));
  cleanup();
  const { mutate } = setup(<CreateThread />, saved);
  change("Directory", "/project");
  await ready();
  fireEvent.click(button("Create thread"));
  expect(mutate.mock.calls.at(-1)?.[0]).toMatchObject({ model: remote.model });
  expect(mutate.mock.calls.at(-1)?.[0]).not.toHaveProperty("effort");
});

test.each(["/stale", "/restricted"])(
  "stale or unsupported inspection cannot enable creation in %s",
  async (cwd) => {
    const saved = preferences();
    const first = setup(launchForm, saved);
    fireEvent.click(button(/\/pending/));
    expect(button("Create empty thread").disabled).toBe(true);
    fireEvent.click(button(new RegExp(cwd)));
    expect(button(/^Permissions:/).textContent).toContain("Choose permissions");
    expect(button("Create empty thread").disabled).toBe(true);
    change("Message", "first prompt");
    expect(button("Start thread and send").disabled).toBe(true);
    expect(first.mutate).not.toHaveBeenCalled();
    if (cwd === "/restricted") {
      choose("Permissions", "Choose permissions");
      expect(button("Start thread and send").disabled).toBe(true);
      choose("Permissions", "Ask for approval");
      expect(button("Start thread and send").disabled).toBe(false);
    }
    cleanup();
    const { mutate } = setup(<CreateThread />, preferences());
    change("Directory", "/project");
    await ready();
    change("Directory", cwd);
    expect(button("Create thread").disabled).toBe(true);
    await waitFor(() =>
      expect(screen.queryByText("Checking settings…")).toBeNull(),
    );
    expect(button("Create thread").disabled).toBe(true);
    expect(mutate).not.toHaveBeenCalled();
  },
);

test.each(["absent", "exec", "corrupt"])(
  "missing harness or corrupt settings use first-use defaults (%s)",
  (name) => {
    const saved = preferences(name);
    if (name === "corrupt") saved.set(key, "{");
    const before = saved.get(key);
    setup(launchForm, saved);
    expect(button(/^Harness:/).textContent).toContain("Local");
    expect(button(/^Permissions:/).textContent).toContain("Ask for approval");
    expect(saved.get(key)).toBe(before);
  },
);

test("editing existing threads is isolated", () => {
  const saved = preferences();
  const before = saved.get(key);
  setup(
    <SessionSettings
      thread={thread}
      serverId="A"
      server="Studio"
      close={vi.fn()}
    />,
    saved,
  );
  expect(button(/^Harness:/).textContent).toContain("Local");
  choose("Permissions", "Read only");
  expect(saved.get(key)).toBe(before);
});

test.each(["Model", "Effort", "Permissions"])(
  "late harness restore closes the open %s picker",
  (label) => {
    const { restore } = setup(launchForm);
    fireEvent.click(button(new RegExp("^" + label + ":")));
    if (label !== "Permissions")
      change("Filter " + label.toLowerCase(), "local-only");
    expect(screen.getByRole("listbox")).toBeTruthy();
    restore(preferences().get(key));
    expect(button(/^Harness:/).textContent).toContain("Remote");
    expect(screen.queryByRole("listbox")).toBeNull();
  },
);

test("file-only launch creates the thread before handing off attachments", async () => {
  const launch = vi.fn();
  const { mutate } = setup(
    <Launch projects={[project]} launch={launch} errors={[]} loading={false} />,
  );
  await waitFor(() =>
    expect(button("Create empty thread").disabled).toBe(false),
  );
  const file = new File([], "empty.log");
  fireEvent.change(screen.getByLabelText("Choose files"), {
    target: { files: [file] },
  });
  expect(mutate).not.toHaveBeenCalled();
  fireEvent.click(button("Start thread and send"));
  await waitFor(() =>
    expect(launch).toHaveBeenCalledWith("A", "42", "", {
      files: [file],
      cwd: project.cwd,
    }),
  );
  expect(mutate).toHaveBeenCalledOnce();
});
test("keeps the composer while projects load", () => {
  setup(<Launch projects={[]} launch={vi.fn()} errors={[]} loading />);
  expect(button("Loading directory…").disabled).toBe(true);
  expect(input("Message")).toBeTruthy();
  expect(button("Create empty thread").disabled).toBe(true);
});
test("keeps inspected labels but never grants send while a model is pending", () => {
  const { mutate } = setup(launchForm);
  choose("Effort", "High");
  choose("Permissions", "Read only");
  change("Message", "first");
  custom("Model", "pending");
  expect(button("Model: pending").getAttribute("aria-busy")).toBe("true");
  expect(button("Effort: High").disabled).toBe(true);
  expect(button("Permissions: Read only").disabled).toBe(true);
  expect(button("Start thread and send").disabled).toBe(true);
  fireEvent.keyDown(input("Message"), { key: "Enter" });
  expect(mutate).not.toHaveBeenCalled();
});

test("idle loaded threads apply only the changed settings after unloading", async () => {
  const close = vi.fn();
  const { mutate } = setup(
    <SessionSettings
      thread={{ ...thread, run_id: "run", session_id: "s", status: "ready" }}
      serverId="A"
      server="Studio"
      close={close}
    />,
  );
  choose("Effort", "High");
  fireEvent.click(button("Unload and apply"));
  await waitFor(() => expect(close).toHaveBeenCalledOnce());
  expect(mutate.mock.calls).toEqual([
    [{ id: "42" }],
    [{ id: "42", effort: "high" }],
  ]);
});

test("a failed unload never commits new model settings", async () => {
  const close = vi.fn();
  const { mutate } = setup(
    <SessionSettings
      thread={{ ...thread, run_id: "run", session_id: "s", status: "ready" }}
      serverId="A"
      server="Studio"
      close={close}
    />,
  );
  mutate.mockRejectedValueOnce(new Error("Busy"));
  choose("Effort", "High");
  await act(async () => fireEvent.click(button("Unload and apply")));
  expect(mutate).toHaveBeenCalledOnce();
  expect(close).not.toHaveBeenCalled();
});

test("a model without an implicit default requires selection, then validates saved effort", async () => {
  const saved = preferences();
  const { mutate } = setup(
    <Launch
      projects={[{ ...project, cwd: "/explicit" }]}
      launch={vi.fn()}
      errors={[]}
      loading={false}
    />,
    saved,
  );
  choose("Model", "Model");
  const submit = () => button("Create empty thread");
  expect(submit().disabled).toBe(true);
  expect(button(/^Effort:/).disabled).toBe(true);
  choose("Model", "standard");
  expect(submit().disabled).toBe(true);
  expect(screen.getByText(/Choose a supported effort/)).toBeTruthy();
  choose("Effort", "Low");
  fireEvent.click(submit());
  expect(mutate).toHaveBeenCalledWith(
    expect.objectContaining({ model: "standard", effort: "low" }),
  );
});

test("a model can be explicitly pinned even if it is the CLI default", async () => {
  const { mutate } = setup(
    <Launch
      projects={[{ ...project, cwd: "/defaults" }]}
      launch={vi.fn()}
      errors={[]}
      loading={false}
    />,
  );
  choose("Model", "standard");
  choose("Permissions", "Full access");
  fireEvent.click(button("Create empty thread"));
  expect(mutate).toHaveBeenCalledWith(
    expect.objectContaining({ model: "standard" }),
  );
});

test("a pending model check cannot turn apply into a standalone unload", async () => {
  setup(
    <SessionSettings
      thread={{ ...thread, status: "ready", run_id: "run", session_id: "s" }}
      serverId="A"
      server="Studio"
      close={vi.fn()}
    />,
  );
  custom("Model", "pending");
  expect(button("Unload and apply").disabled).toBe(true);
  expect(screen.queryByRole("button", { name: "Unload session" })).toBeNull();
});

test("the chooser blocks a custom model which still requires a provider selection", () => {
  setup(
    <SessionSettings
      thread={{ ...thread, cwd: "/explicit", permission_mode: "full-access" }}
      serverId="A"
      server="Studio"
      close={vi.fn()}
    />,
  );
  custom("Model", "unknown/free");
  expect(button("Save changes").disabled).toBe(true);
  expect(button(/^Effort:/).disabled).toBe(true);
  choose("Model", "standard");
  expect(button("Save changes").disabled).toBe(false);
});
