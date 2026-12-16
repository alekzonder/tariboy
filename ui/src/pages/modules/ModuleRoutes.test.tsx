import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Link, MemoryRouter } from "react-router-dom";
import { fireEvent, render, screen } from "@/test/queryRender";
import { DaemonProvider } from "@/components/DaemonProvider";
import { CustomerQuestionNotificationsContext } from "@/components/customerQuestionNotificationsContext";
import { SidebarStateProvider } from "@/pages/terminals/SidebarStateProvider";
import { AppRoutes } from "@/routes";
import { fetchAllAgents } from "@/lib/aggregate";
import { setActiveDaemon } from "@/lib/api";
import { addDaemon } from "@/lib/daemons";
import { routeFetch } from "@/test/fetchRoutes";
import { FakeWebSocket } from "@/test/fakeWebSocket";
import { agentRow } from "@/test/fixtures/apiFixtures";

vi.mock("@/lib/aggregate", () => ({ fetchAllAgents: vi.fn() }));

const result = (value: unknown) => Response.json({ ok: true, result: value });
const catalog = (name: string, ...extra: unknown[]) =>
  result([
    ...extra,
    {
      module: name,
      revision: "first",
      ui: {
        version: 1,
        screens: ["page", "agent", "settings"].map((slot) => ({
          slot,
          id: slot,
          title: `${name} ${slot}`,
          actions: [{ id: "show", label: "Show", command: "show" }],
        })),
      },
    },
  ]);
const list = vi.fn();
const run = vi.fn();

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  FakeWebSocket.install();
  list.mockReset().mockImplementation(() => catalog("demo"));
  run.mockReset().mockImplementation(() => result({ message: "Done" }));
  vi.stubGlobal(
    "fetch",
    routeFetch(
      {
        "GET /api/module-ui": list,
        "POST /api/module-ui/actions": run,
      },
      () => result({}),
    ),
  );
  vi.mocked(fetchAllAgents).mockResolvedValue([
    {
      host: { id: "", label: "Local" },
      agents: [agentRow({ name: "amy" }), agentRow({ name: "bob" })],
    },
  ]);
});
afterEach(() => {
  setActiveDaemon(null);
  vi.unstubAllGlobals();
});

function open(path: string) {
  return render(
    <DaemonProvider>
      <CustomerQuestionNotificationsContext.Provider
        value={{ attention: new Map(), refreshHost: async () => {} }}
      >
        <MemoryRouter initialEntries={[path]}>
          <SidebarStateProvider>
            <Link to="/modules/demo/page?host=local">Switch to local</Link>
            <AppRoutes />
          </SidebarStateProvider>
        </MemoryRouter>
      </CustomerQuestionNotificationsContext.Provider>
    </DaemonProvider>,
  );
}

it("keeps a deep link while the screen disappears and returns", async () => {
  const { client } = open("/modules/demo/page?host=local");
  await screen.findByRole("heading", { name: "demo page" });
  list.mockImplementationOnce(() => result([]));
  await client.invalidateQueries();
  await screen.findByText("Module unavailable.");
  expect(screen.queryByRole("button", { name: "Show" })).toBeNull();
  await client.invalidateQueries();
  await screen.findByRole("heading", { name: "demo page" });
});

it("limits settings links to their slot and keeps navigation on catalog failure", async () => {
  const { client } = open("/settings/modules?host=local");
  const link = await screen.findByRole("link", { name: /demo settings/ });
  expect(link).toHaveAttribute("href", "/settings/modules/demo/settings?host=local");
  expect(screen.queryByRole("link", { name: /demo page/ })).toBeNull();
  fireEvent.click(link);
  await screen.findByRole("heading", { name: "demo settings" });
  list.mockRejectedValue(new Error("offline"));
  await client.invalidateQueries();
  await screen.findByText("Module unavailable.");
  expect(screen.getByRole("link", { name: "Hosts" })).toBeVisible();
});

it("selects the route host and replaces its pages when the host changes", async () => {
  const host = await addDaemon({ label: "Remote", baseURL: "https://remote.example", token: "" });
  list.mockImplementation(({ url }) => catalog(url.startsWith(host.baseURL) ? "remote" : "demo"));
  open("/modules?host=" + host.id);
  const remote = await screen.findByRole("link", { name: /remote page/ });
  expect(remote).toHaveAttribute("href", "/modules/remote/page?host=" + host.id);
  fireEvent.click(screen.getByText("Switch to local"));
  await screen.findByRole("heading", { name: "demo page" });
  expect(screen.queryByRole("link", { name: /remote page/ })).toBeNull();
});

it("binds the agent tab to the selected agent and leaves built-in tabs available", async () => {
  open("/agents/local/amy/modules/demo/agent");
  await screen.findByRole("heading", { name: "demo agent" });
  expect(screen.getByRole("link", { name: /demo agent/ })).toHaveAttribute("aria-current", "page");
  expect(screen.getByRole("link", { name: "Terminal" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Show" }));
  await screen.findByText("Done");
  expect(run.mock.calls[0][0].body.agent).toBe("amy");
  fireEvent.click(screen.getByRole("button", { name: "Open bob" }));
  await screen.findByRole("heading", { name: "bob" });
  expect(screen.queryByText("Done")).toBeNull();
  fireEvent.click(await screen.findByRole("button", { name: "Show" }));
  await screen.findByText("Done");
  expect(run.mock.calls[1][0].body.agent).toBe("bob");
});

it("withdraws malformed catalogs without losing the agent workspace", async () => {
  const { client } = open("/agents/local/amy/modules/demo/agent");
  await screen.findByRole("heading", { name: "demo agent" });
  list.mockImplementation(() => result({ agents: [] }));
  await client.invalidateQueries();
  await screen.findByText("Module unavailable.");
  expect(screen.queryByRole("link", { name: /demo agent/ })).toBeNull();
  expect(screen.queryByRole("button", { name: "Show" })).toBeNull();
  expect(screen.getByRole("link", { name: "Terminal" })).toBeVisible();
});

it("keeps valid agent tabs alongside malformed registrations", async () => {
  list.mockImplementation(() =>
    catalog(
      "demo",
      null,
      {},
      { module: "bad", revision: "first", ui: { version: 1, screens: {} } },
      { module: "bad", revision: "first", ui: { version: 1, screens: [null] } },
    ),
  );
  open("/agents/local/amy/modules/demo/agent");
  await screen.findByRole("heading", { name: "demo agent" });
  expect(screen.getByRole("link", { name: "Terminal" })).toBeVisible();
});
