import { it, expect, vi, afterEach } from "vitest";
import { act, render, screen, fireEvent, waitFor } from "@/test/queryRender";
import GroupsPage from "./GroupsPage";
import { MemoryRouter } from "react-router-dom";

afterEach(() => vi.restoreAllMocks());

it("lists groups and creates a new one", async () => {
  const posts: Array<{ path: string; body: unknown }> = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((path: string, init?: RequestInit) => {
      if (init?.method === "POST")
        posts.push({ path, body: init?.body ? JSON.parse(init.body as string) : undefined });
      const body =
        path === "/api/groups" && (!init || init.method === "GET" || init.method === undefined)
          ? { ok: true, result: { groups: [{ name: "team", lead: "boss", members: 2 }], count: 1 } }
          : { ok: true, result: {} };
      return Promise.resolve({
        ok: true,
        status: 200,
        text: async () => JSON.stringify(body),
      } as Response);
    }),
  );
  render(
    <MemoryRouter>
      <GroupsPage />
    </MemoryRouter>,
  );

  await waitFor(() => expect(screen.getByText("team")).toBeInTheDocument());
  fireEvent.change(screen.getByPlaceholderText("group name"), { target: { value: "newg" } });
  fireEvent.click(screen.getByText("Create"));
  await waitFor(() =>
    expect(
      posts.some((p) => p.path === "/api/groups" && (p.body as { name?: string })?.name === "newg"),
    ).toBe(true),
  );
});

it("edits members and exposes compose and portable archive actions", async () => {
  const calls: Array<{ path: string; method: string; body?: unknown }> = [];
  Object.assign(navigator, { clipboard: { writeText: vi.fn().mockResolvedValue(undefined) } });
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((path: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      calls.push({
        path,
        method,
        body: typeof init?.body === "string" ? JSON.parse(init.body) : init?.body,
      });
      let result: unknown = {};
      if (path === "/api/groups")
        result = { groups: [{ name: "team", lead: "boss", members: 2 }], count: 1 };
      if (path === "/api/groups/team")
        result = { name: "team", lead: "boss", members: ["boss", "worker"], shared_dir: "/shared" };
      if (path === "/api/groups/team/compose") result = { name: "team", yaml: "version: 1\n" };
      if (path === "/api/groups/team/export")
        return Promise.resolve({
          ok: true,
          status: 200,
          blob: async () => new Blob(["archive"]),
        } as Response);
      return Promise.resolve({
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ ok: true, result }),
      } as Response);
    }),
  );
  render(
    <MemoryRouter>
      <GroupsPage />
    </MemoryRouter>,
  );

  fireEvent.click(await screen.findByText("team"));
  fireEvent.click(await screen.findByRole("button", { name: "Remove worker" }));
  await waitFor(() =>
    expect(
      calls.some(
        (call) => call.method === "DELETE" && call.path === "/api/groups/team/members/worker",
      ),
    ).toBe(true),
  );

  fireEvent.click(screen.getByRole("button", { name: "Copy compose YAML" }));
  await waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalledWith("version: 1\n"));
  expect(screen.getByRole("button", { name: "Export team archive" })).toBeInTheDocument();
  expect(screen.getByLabelText("Import compose YAML")).toBeInTheDocument();
  expect(screen.getByLabelText("Import team archive")).toBeInTheDocument();
});

it("previews a team archive and waits for explicit confirmation before apply", async () => {
  const paths: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((path: string, init?: RequestInit) => {
      paths.push(`${init?.method ?? "GET"} ${path}`);
      if (path === "/api/team-imports")
        return Promise.resolve({
          ok: true,
          status: 200,
          json: async () => ({
            result: {
              import_id: "imp-1",
              team: "portable",
              yaml: "version: 1",
              images: [{ ref: "img:v1" }],
            },
          }),
        } as Response);
      const result =
        path === "/api/groups"
          ? { groups: [] }
          : path === "/api/team-imports/imp-1"
            ? {
                import_id: "imp-1",
                team: "portable",
                status: "complete",
                steps: [],
                updated_at: "now",
              }
            : { complete: true };
      return Promise.resolve({
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ ok: true, result }),
      } as Response);
    }),
  );
  render(
    <MemoryRouter>
      <GroupsPage />
    </MemoryRouter>,
  );
  fireEvent.change(await screen.findByLabelText("Import team archive"), {
    target: { files: [new File(["archive"], "team.tar.gz", { type: "application/gzip" })] },
  });

  expect(await screen.findByText("portable")).toBeInTheDocument();
  expect(screen.getByLabelText("Imported team image ref 0")).toHaveValue("img:v1");
  expect(paths).not.toContain("POST /api/team-imports/imp-1/apply");
  fireEvent.click(screen.getByRole("button", { name: "Confirm and import team" }));
  await waitFor(() => expect(paths).toContain("POST /api/team-imports/imp-1/apply"));
});

it("previews pasted YAML and requires an explicit existing-team resolution", async () => {
  const calls: Array<{ path: string; body?: Record<string, unknown> }> = [];
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((path: string, init?: RequestInit) => {
      const body =
        typeof init?.body === "string"
          ? (JSON.parse(init.body) as Record<string, unknown>)
          : undefined;
      calls.push({ path, body });
      const result =
        path === "/api/groups"
          ? { groups: [] }
          : path === "/api/team-imports/preview-yaml"
            ? {
                import_id: "yaml-1",
                team: "team",
                yaml: "version: 1\ngroups:\n  team: {}\n",
                images: [],
                agents: [],
                groups: [
                  {
                    name: "team",
                    action: "choose",
                    conflict: true,
                    message: "destination team exists",
                  },
                ],
              }
            : path === "/api/team-imports/yaml-1"
              ? {
                  import_id: "yaml-1",
                  team: "team",
                  status: "complete",
                  steps: [],
                  updated_at: "now",
                }
              : { complete: true };
      return Promise.resolve({
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ ok: true, result }),
      } as Response);
    }),
  );
  render(
    <MemoryRouter>
      <GroupsPage />
    </MemoryRouter>,
  );
  fireEvent.change(screen.getByLabelText("Import compose YAML"), {
    target: { value: "version: 1\ngroups:\n  team: {}\n" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Preview YAML" }));
  expect(await screen.findByText(/destination team exists/)).toBeInTheDocument();
  expect(calls.some((call) => call.path === "/api/team-imports/yaml-1/apply")).toBe(false);
  fireEvent.click(screen.getByLabelText("Update existing team"));
  fireEvent.click(screen.getByRole("button", { name: "Confirm and import team" }));
  await waitFor(() =>
    expect(
      calls.find((call) => call.path === "/api/team-imports/yaml-1/apply")?.body?.update_existing,
    ).toBe(true),
  );
});

it("opens the team named by the workspace management link", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((path: string) =>
      Promise.resolve({
        ok: true,
        status: 200,
        text: async () =>
          JSON.stringify({
            ok: true,
            result:
              path === "/api/groups/team"
                ? { name: "team", lead: "boss", members: ["boss"], shared_dir: "/shared" }
                : { groups: [{ name: "team", lead: "boss", members: 1 }] },
          }),
      } as Response),
    ),
  );
  render(
    <MemoryRouter initialEntries={["/settings/teams?team=team"]}>
      <GroupsPage />
    </MemoryRouter>,
  );
  expect(await screen.findByLabelText("team name")).toHaveValue("team");
  // Each read happens once: the effects do not loop on their own results.
  await new Promise((resolve) => setTimeout(resolve, 50));
  const paths = vi.mocked(fetch).mock.calls.map(([path]) => path);
  expect(paths.filter((path) => path === "/api/groups")).toHaveLength(1);
  expect(paths.filter((path) => path === "/api/groups/team")).toHaveLength(1);
});

it("resumes a saved team import after a reload and forgets it once complete", async () => {
  localStorage.setItem("tariboy:team-import", JSON.stringify({ id: "imp-9", hostId: "" }));
  let reads = 0;
  vi.stubGlobal(
    "fetch",
    vi.fn().mockImplementation((path: string) => {
      const result =
        path === "/api/team-imports/imp-9"
          ? {
              import_id: "imp-9",
              team: "portable",
              status: reads++ === 0 ? "running" : "complete",
              steps: [],
              updated_at: "now",
            }
          : { groups: [] };
      return Promise.resolve({
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ ok: true, result }),
      } as Response);
    }),
  );
  render(
    <MemoryRouter>
      <GroupsPage />
    </MemoryRouter>,
  );

  await waitFor(() => expect(reads).toBeGreaterThan(1));
  await waitFor(() => expect(localStorage.getItem("tariboy:team-import")).toBeNull());
});

it("drops an unreadable saved team import", async () => {
  localStorage.setItem("tariboy:team-import", "{broken");
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ ok: true, result: { groups: [] } }),
    } as Response),
  );
  render(
    <MemoryRouter>
      <GroupsPage />
    </MemoryRouter>,
  );

  await waitFor(() => expect(localStorage.getItem("tariboy:team-import")).toBeNull());
  expect(vi.mocked(fetch).mock.calls.map(([path]) => String(path))).not.toContain(
    "/api/team-imports/imp-9",
  );
});

it("still lists groups when storage is blocked", async () => {
  const original = Object.getOwnPropertyDescriptor(globalThis, "localStorage")!;
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    get() {
      throw new Error("blocked");
    },
  });
  try {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        text: async () =>
          JSON.stringify({ ok: true, result: { groups: [{ name: "team", lead: "boss" }] } }),
      } as Response),
    );
    render(
      <MemoryRouter>
        <GroupsPage />
      </MemoryRouter>,
    );
    expect(await screen.findByText("team")).toBeInTheDocument();
  } finally {
    Object.defineProperty(globalThis, "localStorage", original);
  }
});

it("distinguishes unavailable groups from an empty list and retries the selected team", async () => {
  let offline = true;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string) => {
      if (offline) throw new Error("module offline");
      const team = { name: "red", lead: "", members: [] };
      return Response.json({
        ok: true,
        result: path === "/api/groups" ? { groups: [{ ...team, members: 0 }] } : team,
      });
    }),
  );
  render(
    <MemoryRouter initialEntries={["/?team=red"]}>
      <GroupsPage />
    </MemoryRouter>,
  );
  expect(await screen.findByRole("alert")).toHaveTextContent(/Groups unavailable.*module offline/);
  expect(screen.queryByText("No groups.")).toBeNull();
  expect(screen.getByText("Create")).toBeDisabled();
  offline = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByLabelText("team lead")).toBeEnabled();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("retries the manually selected team after a failed inspection", async () => {
  let offline = true;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string) => {
      const team = { name: "red", lead: "", members: [] };
      if (path === "/api/groups/red" && offline) throw new Error("module offline");
      return Response.json({
        ok: true,
        result: path === "/api/groups" ? { groups: [{ ...team, members: 0 }] } : team,
      });
    }),
  );
  render(
    <MemoryRouter>
      <GroupsPage />
    </MemoryRouter>,
  );
  fireEvent.click(await screen.findByText("red"));
  expect(await screen.findByRole("alert")).toHaveTextContent("module offline");
  offline = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByLabelText("team lead")).toBeEnabled();
});

it.each(["list", "inspection"])(
  "ignores an older %s failure after a successful retry",
  async (slow) => {
    let reject!: (error: Error) => void;
    const pending = new Promise<Response>((_, fail) => {
      reject = fail;
    });
    let lists = 0;
    let inspections = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (path: string) => {
        if (path === "/api/groups") {
          lists++;
          if (lists === 2 && slow === "list") return pending;
          return Response.json({
            ok: true,
            result: {
              groups: [
                { name: "red", members: 0 },
                { name: "blue", members: 0 },
              ],
            },
          });
        }
        if (path === "/api/groups/red") {
          inspections++;
          if (inspections === 1) throw new Error("offline");
          if (slow === "inspection") return pending;
        }
        return Response.json({
          ok: true,
          result: { name: path.split("/").pop(), lead: "", members: [] },
        });
      }),
    );
    render(
      <MemoryRouter>
        <GroupsPage />
      </MemoryRouter>,
    );
    fireEvent.click(await screen.findByText("red"));
    const retry = await screen.findByRole("button", { name: "Retry" });
    fireEvent.click(retry);
    if (slow === "list") fireEvent.click(retry);
    fireEvent.click(screen.getByText("blue"));
    await waitFor(() => expect(screen.getByLabelText("team name")).toHaveValue("blue"));
    await act(async () => reject(new Error("late failure")));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByLabelText("team name")).toHaveValue("blue");
  },
);
