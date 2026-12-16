import type { Mock } from "vitest";
import { expect, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@/test/queryRender";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { DaemonProvider } from "@/components/DaemonProvider";
import { CustomerQuestionNotificationsContext } from "@/components/customerQuestionNotificationsContext";
import { fetchAllAgents } from "@/lib/aggregate";
import type { AgentActionResult, ImageManifest, ImageSummary } from "@/lib/api";
import { addDaemon } from "@/lib/daemons";
import { resetWorkspacesForTest } from "@/lib/workspaces";
import { SidebarStateProvider } from "@/pages/terminals/SidebarStateProvider";
import TerminalsPage from "@/pages/terminals/TerminalsPage";
import DaemonsPage from "@/pages/DaemonsPage";
import { TitlebarSlotContext } from "@/pages/terminals/titlebarSlotContext";
import { RoutedLocation } from "./RoutedLocation";
import { agentRow, agentView, imageSummary } from "@/test/fixtures/apiFixtures";

/** The mocked api calls every TerminalsPage test file records; each file
 *  creates them in its own `vi.hoisted` block, because Vitest hoists only
 *  within the test file itself. Mocks that are not set up here are left to
 *  the tests that read them. */
export interface TerminalsPageCalls {
  agentGetOn: Mock<(...args: never[]) => Promise<unknown>>;
  apiOn: Mock<(...args: never[]) => Promise<unknown>>;
  imageManifestGet: Mock<(...args: never[]) => Promise<ImageManifest>>;
  listImages: Mock<(...args: never[]) => Promise<{ images: ImageSummary[]; count: number }>>;
  startAgent: Mock<(...args: never[]) => Promise<AgentActionResult>>;
}

export const cloneProjection = agentView({
  name: "source",
  image: "worker:v1",
  digest: "sha256",
  state: "stopped",
  cwd: "/managed/source",
  configured_cwd: "",
  harness: "codex",
  model: "gpt-5",
  effort: "high",
  interactive: true,
  enabled: false,
  interval_s: 0,
  timeout_s: 0,
  hard_timeout_s: 0,
  on_timeout: "restart",
  on_error: "restart",
  max_idle_iterations: 0,
  user_prompt: "",
  env: {},
  capabilities: [],
  messages_batch: 10,
  messages_max_queue: 1000,
  alias: "",
  notes: "",
  color: "",
});

export function setupTerminalsPage({
  agentGetOn,
  apiOn,
  imageManifestGet,
  listImages,
  startAgent,
}: TerminalsPageCalls) {
  localStorage.clear();
  sessionStorage.clear();
  resetWorkspacesForTest();
  apiOn.mockReset().mockResolvedValue(undefined);
  vi.mocked(fetchAllAgents).mockResolvedValue([
    {
      host: { id: "", label: "This daemon (local)" },
      agents: [
        agentRow({
          name: "a1",
          image: "bare:latest",
          state: "running",
          harness: "claude",
          interactive: true,
        }),
        agentRow({
          name: "a2",
          image: "img",
          state: "running",
          harness: "claude",
          interactive: false,
        }),
      ],
    },
    { host: { id: "d1", label: "prod" }, agents: [], error: "unauthorized: nope" },
  ]);
  listImages.mockResolvedValue({
    images: [imageSummary({ name: "worker", tag: "v1", bare: false })],
    count: 1,
  });
  imageManifestGet.mockResolvedValue({
    schema_version: 1,
    name: "worker",
    tag: "v1",
    built_at: "2026-07-29T00:00:00Z",
    parents: null,
    capabilities: null,
    skills: null,
    requires_secrets: null,
    harness: { type: "codex", interactive: false },
    env: null,
    policy: {},
    layers: null,
  });
  startAgent.mockResolvedValue({ name: "new-agent", action: "start" });
  agentGetOn.mockResolvedValue(cloneProjection);
}

const titlebarSlots: HTMLElement[] = [];

export function cleanupTerminalsPage() {
  for (const slot of titlebarSlots.splice(0)) slot.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
}

export function renderAt(path: string, attention: ReadonlyMap<string, number> = new Map()) {
  // Stand in for the App titlebar slots the workspace switcher and the search
  // portal into.
  const workspace = document.body.appendChild(document.createElement("div"));
  workspace.dataset.testid = "titlebar-workspace-slot";
  const search = document.body.appendChild(document.createElement("div"));
  titlebarSlots.push(workspace, search);
  return render(
    <TitlebarSlotContext.Provider value={{ workspace, search }}>
      <DaemonProvider>
        <CustomerQuestionNotificationsContext.Provider
          value={{ attention, refreshHost: async () => {} }}
        >
          <MemoryRouter initialEntries={[path]}>
            <SidebarStateProvider>
              <RoutedLocation />
              <Routes>
                <Route path="/" element={<TerminalsPage />} />
                <Route path="/terminals" element={<TerminalsPage />} />
                <Route path="/terminals/:hostId/:agent" element={<TerminalsPage />} />
                <Route path="/agents/:hostId/:agent/:tab" element={<TerminalsPage />} />
                <Route path="/agents/:hostId/teams/:team" element={<TerminalsPage />} />
                <Route path="/servers/:hostId/mail" element={<TerminalsPage />} />
                <Route path="/inbox" element={<TerminalsPage serverView="mail" scoped />} />
                <Route path="/tasks" element={<TerminalsPage serverView="tasks" scoped />} />
                <Route path="/settings" element={<TerminalsPage serverView="settings" scoped />}>
                  <Route path="hosts" element={<DaemonsPage />} />
                  <Route path="agent-defaults" element={<p>Agent defaults page</p>} />
                  <Route path="maintenance" element={<p>Maintenance page</p>} />
                </Route>
              </Routes>
            </SidebarStateProvider>
          </MemoryRouter>
        </CustomerQuestionNotificationsContext.Provider>
      </DaemonProvider>
    </TitlebarSlotContext.Provider>,
  );
}

export function mockRowRects(tops: Record<string, number>) {
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
    this: HTMLElement,
  ) {
    const top = tops[this.getAttribute("aria-label") ?? ""] ?? 0;
    return {
      left: 0,
      top,
      width: 100,
      height: 20,
      right: 100,
      bottom: top + 20,
      x: 0,
      y: top,
      toJSON: () => ({}),
    };
  });
}

export async function keyboardMove(label: string, direction: "ArrowUp" | "ArrowDown") {
  const row = screen.getByRole("button", { name: label });
  fireEvent.keyDown(row, { code: "Space" });
  await waitFor(() => expect(row).toHaveAttribute("aria-pressed", "true"));
  fireEvent.keyDown(document, { code: direction });
  fireEvent.keyDown(document, { code: "Space" });
  await waitFor(() => expect(row).not.toHaveAttribute("aria-pressed"));
}

/** Register "prod" in the real (jsdom) registry under the id the mocked
 *  fetchAllAgents reports, so the manage menu operates on a real entry. */
export async function registerProd(): Promise<string> {
  const meta = await addDaemon({ label: "prod", baseURL: "http://127.0.0.1:9992", token: "tok" });
  vi.mocked(fetchAllAgents).mockResolvedValue([
    { host: { id: "", label: "This daemon (local)" }, agents: [] },
    { host: { id: meta.id, label: "prod" }, agents: [] },
  ]);
  return meta.id;
}

// Radix opens a DropdownMenu on pointerdown, which jsdom's fireEvent.click
// does not synthesize — drive it from the keyboard instead.
export async function openManageMenu(label = "prod"): Promise<void> {
  fireEvent.keyDown(await screen.findByRole("button", { name: `manage ${label}` }), {
    key: "Enter",
  });
}
