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
  DataProvider,
  WorkspaceProvider,
  type DataHost,
} from "@tariboy/ui-sdk";

import type {
  CatalogListResult,
  CatalogInspectParams,
} from "@tariboy/library-client";
import { Library } from "../../../modules/library/ui/src/screen";

afterEach(cleanup);

function setup() {
  const sources = [
    { id: "my", name: "My Library", kind: "local", writable: true },
    { id: "external", name: "superpowers", kind: "git", writable: false },
    { id: "team", name: "team", kind: "git", branch: "main", writable: true },
    { id: "cloud", name: "Published", kind: "registry", writable: false },
  ];
  const entries = [
    ["my", "skill", "code-review"],
    ["external", "skill", "code-review"],
    ["team", "image-source", "reviewer"],
    ["cloud", "image", "reviewer:1.0"],
    ["my", "mcp", "playwright"],
  ].map(([source_id, kind, name]) => ({
    name,
    ref: {
      source_id,
      kind,
      path: kind === "image" ? "ghcr.io/team/" + name : kind + "s/" + name,
      revision: "rev-" + source_id,
    },
    status: kind === "image" ? "remote" : "ready",
    writable: !!sources.find((s) => s.id === source_id)?.writable,
    ...(kind === "mcp" ? { command: "bin/server" } : {}),
  }));
  const page: CatalogListResult = { sources, entries, issues: [] };
  const state = {
    profileId: "1",
    loading: false,
    offline: false,
    compatible: true,
  };
  const call = vi.fn(
    async (method: string, params: unknown): Promise<unknown> => {
      if (method === "library.catalog.prepare")
        return (params as { ref: unknown }).ref;
      if (method === "library.catalog.save") return entries[0];
      throw Error("Rejected " + method + String(params));
    },
  );
  const read = vi.fn(
    (method: string, params: CatalogInspectParams, id: string) => {
      if (!id) return {};
      if (method === "library.catalog.list" && state.loading)
        return { isLoading: true };
      if (method === "library.catalog.list")
        return state.offline
          ? { error: new Error("Server offline") }
          : { data: id === "A" ? page : { sources, entries: [], issues: [] } };
      if (method === "library.catalog.inspect")
        return {
          data: {
            entry: entries.find(
              (e) =>
                e.ref === params ||
                (e.ref.path === params.path &&
                  e.ref.source_id === params.source_id),
            ),
            files: [
              {
                path:
                  params.kind === "image-source"
                    ? "Tariboyfile.yaml"
                    : "SKILL.md",
                content: "Review carefully.",
              },
            ],
            args: ["--label", "a b"],
            head: "head",
            branch: "main",
            repository: "team",
            upstream: "base",
            changes: [
              {
                path: "images/reviewer/Tariboyfile.yaml",
                status: "new",
                size: BigInt(12),
                sha256: "abc",
              },
            ],
          },
        };
      if (method === "core.thread.environment")
        return { data: { revision: "env", state: "ready" } };
      if (method === "core.thread.list")
        return {
          data: [
            {
              id: "thread",
              title: "Test thread",
              cwd: "/repo",
              harness: "codex",
            },
          ],
        };
      return { data: [] };
    },
  );
  const host = {
    servers: (req?: unknown) =>
      req && !state.compatible
        ? []
        : [
            { id: "A", name: "Studio A" },
            { id: "B", name: "Studio B" },
          ],
    connection: () => ({
      status: "connected",
      profileId: state.profileId,
      apis: { core: "1.13.0", library: state.compatible ? "1.2.0" : undefined },
    }),
    rpc: () => ({ call }),
    useRead: (
      { method }: { method: string },
      params: CatalogInspectParams,
      { serverId }: { serverId: string },
    ) => read(method, params, serverId),
    useWatches: () => [{ data: { items: [] } }],
    useMutation: ({ method }: { method: string }) => ({
      mutate: (params: unknown) => call(method, params),
    }),
    usePreference: (_owner: string, _key: string, initial: unknown) =>
      useState(initial),
  } as unknown as DataHost;
  const open = vi.fn();
  const view = (serverId = "A") => (
    <WorkspaceProvider
      value={{
        workspace: {
          workspaceId: "demo",
          screen: "library.catalog",
          params: {},
          serverId,
        },
        navigation: { open, href: () => "#" },
        slot: () => null,
      }}
    >
      <DataProvider value={host}>
        <Library serverId={serverId} />
      </DataProvider>
    </WorkspaceProvider>
  );
  const app = render(view());
  return {
    state,
    read,
    call,
    open,
    entries,
    page,
    update: (id?: string) => app.rerender(view(id)),
  };
}
function click(name: string | RegExp) {
  fireEvent.click(screen.getByRole("button", { name }));
}
function fill(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
}
test("search exposes origins", () => {
  const { update, state, read } = setup();
  click("superpowers");
  expect(screen.getAllByText("code-review")).toHaveLength(1);
  fill("Search all sources", "review");
  expect(screen.getAllByText("code-review")).toHaveLength(2);
  click(/code-review.*superpowers/);
  expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
  click("Back to results");
  expect(screen.getAllByText("code-review")).toHaveLength(2);
  click(/code-review.*My Library/);
  expect(screen.getByRole("button", { name: "Edit" })).toBeTruthy();
  click("Back to results");
  click(/reviewer.*team.*Build/);
  expect(screen.getByRole("button", { name: "Build locally" })).toBeTruthy();
  click("Back to results");
  click(/reviewer:1.0.*Published/);
  expect(screen.getByRole("button", { name: "Pull image" })).toBeTruthy();
  update("B");
  expect(screen.getByText("No results")).toBeTruthy();
  state.offline = true;
  update();
  expect(screen.getByText("Server offline")).toBeTruthy();
  state.offline = false;
  click("Retry");
  expect(screen.getAllByText("code-review")).toHaveLength(2);
  click(/code-review.*My Library/);
  state.profileId = "2";
  update();
  expect(screen.queryByText("Edit")).toBeNull();
  state.compatible = false;
  read.mockClear();
  update();
  expect(screen.queryByText("New skill")).toBeNull();
  expect(read).not.toHaveBeenCalled();
});
test("MCP confirmation uses the inspected arguments and exact revision", async () => {
  const { call, entries, open } = setup();
  click(/playwright.*My Library/);
  expect(screen.getByText(/\["--label","a b"\]/)).toBeTruthy();
  expect(screen.getByText(/rev-my/)).toBeTruthy();
  fill("Target thread", "thread");
  expect(call).not.toHaveBeenCalled();
  click("Allow and connect");
  await waitFor(() =>
    expect(call).toHaveBeenCalledWith("core.thread.configure", {
      id: "thread",
      environment: {
        revision: "env",
        add: [entries[4].ref],
        approved_mcp: [entries[4].ref],
      },
    }),
  );
  expect(open).not.toHaveBeenCalled();
});
test("requires a description for skills", async () => {
  const { call } = setup();
  click("New skill");
  fill("Name", "demo");
  fill("Instructions", "Review changes");
  click("Save skill");
  expect(call).not.toHaveBeenCalled();
  fill("Description", "Check patches");
  click("Save skill");
  await waitFor(() =>
    expect(call).toHaveBeenCalledWith(
      "library.catalog.save",
      expect.objectContaining({
        files: [
          {
            path: "SKILL.md",
            content:
              '---\nname: "demo"\ndescription: "Check patches"\n---\n\nReview changes',
          },
        ],
      }),
    ),
  );
});

test("edits retain path and revision", async () => {
  const { call } = setup();
  click(/code-review.*My Library/);
  click("Edit");
  fill("SKILL.md", "Updated");
  click("Save changes");
  await waitFor(() =>
    expect(call).toHaveBeenCalledWith(
      "library.catalog.save",
      expect.objectContaining({
        source_id: "my",
        path: "skills/code-review",
        expected_revision: "rev-my",
        files: [{ path: "SKILL.md", content: "Updated" }],
      }),
    ),
  );
});
test("building over a tag requires confirmation tied to its digest", async () => {
  const { entries, call, update } = setup();
  const local = {
    ...entries[2],
    name: "reviewer:trial",
    ref: {
      source_id: "images",
      kind: "image",
      path: "reviewer:trial",
      revision: "observed",
    },
  };
  entries.push(local);
  update();
  click(/reviewer.*team.*Build/);
  click("Build locally");
  expect(call).not.toHaveBeenCalled();
  fireEvent.click(screen.getByLabelText("Replace this local tag"));
  local.ref.revision = "changed";
  update();
  click("Build locally");
  expect(call).not.toHaveBeenCalled();
  fireEvent.click(screen.getByLabelText("Replace this local tag"));
  click("Build locally");
  expect(call).toHaveBeenCalledWith("daemon.operation.start", {
    method: "library.image.build",
    params: {
      name: "reviewer",
      tag: "trial",
      ref: entries[2].ref,
      replace_digest: "changed",
    },
  });
});
test("Git commits only checked repository paths before a separate push", async () => {
  const { call, entries } = setup();
  entries[2].ref.path = "images/reviewer";
  click(/reviewer.*team.*Build/);
  click("Commit changes");
  click("Commit");
  expect(call).not.toHaveBeenCalled();
  fireEvent.click(screen.getByLabelText(/images\/reviewer\/Tariboyfile.yaml/));
  click("Commit");
  expect(call).toHaveBeenCalledWith("library.catalog.commit", {
    ref: entries[2].ref,
    expected_revision: "head",
    message: "Update reviewer",
    paths: ["images/reviewer/Tariboyfile.yaml"],
  });
  expect(call).toHaveBeenCalledTimes(1);
  click("Back to item");
  click("Push commit");
  click("Push commit");
  expect(call).toHaveBeenLastCalledWith("library.catalog.push", {
    source_id: "team",
    branch: "main",
    commit: "head",
    expected_head: "base",
  });
});
test("an implicit latest pull cannot replace a known local tag without review", () => {
  const { entries, call, update } = setup();
  entries[3].ref.path = "ghcr.io/team/reviewer";
  entries.push({
    ...entries[3],
    status: "ready",
    name: "ghcr.io/team/reviewer:latest",
    ref: {
      source_id: "images",
      kind: "image",
      path: "ghcr.io/team/reviewer:latest",
      revision: "observed",
    },
  });
  update();
  click(/reviewer:1.0.*Published/);
  click("Pull image");
  expect(call).not.toHaveBeenCalled();
  fireEvent.click(screen.getByLabelText("Replace this local tag"));
  click("Pull image");
  expect(call).toHaveBeenCalledWith("daemon.operation.start", {
    method: "core.image.pull",
    params: { ref: "ghcr.io/team/reviewer:latest", replace_digest: "observed" },
  });
});
test("a delayed directory switch hides the previous directory's actionable entries", () => {
  const { entries, page, state, update, call } = setup();
  const skill = (id: string) => ({
    ...entries[0],
    ref: { ...entries[0].ref, source_id: id },
  });
  const source = {
    id: "cwd:A",
    name: "Working directory",
    kind: "cwd",
    writable: false,
  };
  page.sources!.push(source);
  entries.push(skill(source.id));
  update();
  click("Working directory");
  expect(screen.getAllByText("code-review")).toHaveLength(1);
  state.loading = true;
  fill("Working directory", "/repo");
  expect(screen.queryByText("code-review")).toBeNull();
  expect(screen.queryByText("New image")).toBeNull();
  source.id = "cwd:B";
  entries[entries.length - 1] = skill(source.id);
  state.loading = false;
  update();
  click(/code-review.*Working directory/);
  expect(screen.getByText("Try in new thread")).toBeTruthy();
  expect(call).not.toHaveBeenCalled();
});
test("image members survive identical refs and block saving removed revisions", () => {
  const { entries, update, call } = setup();
  click("New image");
  fill("Name", "audit");
  const choice = () =>
    screen.getByLabelText("code-review · My Library") as HTMLInputElement;
  fireEvent.click(choice());
  entries[0] = { ...entries[0], ref: { ...entries[0].ref } };
  update();
  expect(choice().checked).toBe(true);
  entries[0] = { ...entries[0], ref: { ...entries[0].ref, revision: "new" } };
  update();
  expect(choice().checked).toBe(false);
  click("Save image source");
  expect(call).not.toHaveBeenCalled();
  expect(screen.getByRole("alert").textContent).toMatch(/unavailable/);
});
test("a failed local image inventory blocks tag pulls until a successful retry", () => {
  const { page, update, call } = setup();
  page.issues = [{ source_id: "images", message: "Local images unavailable" }];
  update();
  click(/reviewer:1.0.*Published/);
  expect(screen.queryByText("Pull image")).toBeNull();
  expect(call).not.toHaveBeenCalled();
  page.issues = [];
  click("Retry");
  click("Pull image");
  expect(call).toHaveBeenCalledWith("daemon.operation.start", {
    method: "core.image.pull",
    params: { ref: "ghcr.io/team/reviewer:1.0", replace_digest: "" },
  });
});

test.each(["Refresh", "Remove source"])(
  "late %s preserves a new draft",
  async (action) => {
    const { call, read } = setup();
    const pending = Promise.withResolvers<unknown>();
    call.mockReturnValueOnce(pending.promise);
    click("team");
    click(action);
    if (action === "Remove source") click("Confirm removal");
    click("My Library");
    click("New skill");
    fill("Name", "unsaved");
    read.mockClear();
    await act(async () => pending.resolve({}));
    expect(read).not.toHaveBeenCalled();
    expect(screen.getByDisplayValue("unsaved")).toBeTruthy();
  },
);

test("preparing a skill cannot authorize an unrelated MCP or a changed revision", async () => {
  const { prepareResource } =
    await import("../../../modules/library/ui/src/api");
  const ref = {
    kind: "skill",
    source_id: "my",
    path: "skills/demo",
    revision: "1",
  };
  const expected = { ...ref, source_id: "module:library:my" };
  const call = vi.fn().mockResolvedValue(expected);
  const prepare = prepareResource.bind({
    call,
  } as unknown as import("@tariboy/client").RpcClient);
  await expect(prepare({ ref })).resolves.toEqual(expected);
  for (const change of [
    { kind: "mcp" },
    { path: "other" },
    { revision: "2" },
    { source_id: "module:other:my" },
  ]) {
    call.mockResolvedValue({ ...expected, ...change });
    await expect(prepare({ ref })).rejects.toThrow(/selection/);
  }
});

test("a newer catalog kind leaves known resources usable", () => {
  const { entries, update } = setup();
  entries.push({
    ...entries[0],
    name: "future item",
    ref: { ...entries[0].ref, kind: "future" },
  });
  update();
  expect(screen.queryByText("future item")).toBeNull();
  click(/code-review.*My Library/);
});

test("create a local prompt from the existing Library toolbar", () => {
  setup();
  fireEvent.click(screen.getByRole("button", { name: "New prompt" }));
  expect(screen.getByLabelText("Prompt")).toBeTruthy();
});

test("conflicting create keeps the local draft", async () => {
  const { call } = setup();
  call.mockRejectedValueOnce(Error("Already exists"));
  click("New prompt");
  fill("Name", "summary");
  fill("Prompt", "Don't discard this");
  click("Save prompt");
  expect(await screen.findByText("Already exists")).toBeTruthy();
  expect(screen.getByDisplayValue("Don't discard this")).toBeTruthy();
});
