import { useState } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { QueryClientProvider } from "@tanstack/react-query";
import { queryClient } from "@/lib/queryClient";
import BuiltImages from "@/pages/images/BuiltImages";
import { ImageArchiveImport } from "@/pages/images/built/ImageArchiveImport";
import LibraryImagesPage from "@/pages/images/LibraryImagesPage";
import ImageTemplate from "@/pages/images/ImageTemplate";
import ImageOverview from "@/pages/ImageOverview";
import { ImageLayout } from "@/components/ImageLayout";
import AgentConfigurationTab from "@/pages/agents/AgentConfigurationTab";
import { AgentNameContext, AgentStatusContext } from "@/lib/agent";
import type { AgentView } from "@/lib/api";
import { ApiProvider } from "@/components/ApiProvider";
import { DaemonProvider } from "@/components/DaemonProvider";
import { Toaster } from "@/components/ui/sonner";
import { routeFetch, type FetchRequest } from "@/test/fetchRoutes";
import { operationStarted } from "@/test/fixtures/apiFixtures";
import "@/index.css";

declare global {
  interface Window {
    __imageApplyRef?: string;
    __imageBuild?: unknown;
    __imageTransferRequests?: Array<{ method: string; url: string }>;
    __finishImageTransfer?: () => void;
  }
}

const fixtureMode = new URLSearchParams(window.location.search).get("mode") ?? "built";

const envelope = (result: unknown) =>
  new Response(JSON.stringify({ ok: true, result }), {
    status: 200,
    headers: { "content-type": "application/json" },
  });

const failure = (status: number, message: string) =>
  new Response(
    JSON.stringify({
      ok: false,
      error: { code: "image_ref_conflict", message },
    }),
    {
      status,
      headers: { "content-type": "application/json" },
    },
  );

const transferHosts = [
  { id: "source", label: "Source server", baseURL: "https://source.tariboy.test", state: "ready" },
  {
    id: "conflict",
    label: "Conflict target",
    baseURL: "https://conflict.tariboy.test",
    state: "ready",
  },
  { id: "ready", label: "Ready target", baseURL: "https://ready.tariboy.test", state: "ready" },
  {
    id: "present",
    label: "Already present target",
    baseURL: "https://present.tariboy.test",
    state: "ready",
  },
  {
    id: "unavailable",
    label: "Unavailable target",
    baseURL: "https://unavailable.tariboy.test",
    state: "failed",
  },
];

const cancellationTransferHosts = [
  { id: "source", label: "Source server", baseURL: "https://source.tariboy.test", state: "ready" },
  {
    id: "in-flight",
    label: "In-flight target",
    baseURL: "https://in-flight.tariboy.test",
    state: "ready",
  },
  {
    id: "cancelled-a",
    label: "Cancelled target A",
    baseURL: "https://cancelled-a.tariboy.test",
    state: "ready",
  },
  {
    id: "cancelled-b",
    label: "Cancelled target B",
    baseURL: "https://cancelled-b.tariboy.test",
    state: "ready",
  },
];

const fixtureTransferHosts =
  fixtureMode === "transfer-cancel" ? cancellationTransferHosts : transferHosts;

let pendingRef = "";
let activated = false;
const agentView: AgentView = {
  name: "worker",
  image: "basic:latest",
  digest: "basic-digest",
  state: "stopped",
  cwd: "/srv/worker",
  harness: "codex",
  model: "",
  effort: "",
  interactive: false,
  enabled: false,
  interval_s: 0,
  timeout_s: 60,
  hard_timeout_s: 120,
  on_timeout: "restart",
  on_error: "restart",
  max_idle_iterations: 0,
  user_prompt: "",
  env: {},
  capabilities: [],
  group: null,
  alias: "",
  notes: "",
};

// The full URL of a request, so transfer checks see which host it targets.
const fullURL = (req: FetchRequest) => new URL(req.url, window.location.origin);

const recordTransferRequest = (req: FetchRequest) => {
  window.__imageTransferRequests ??= [];
  window.__imageTransferRequests.push({ method: req.method, url: fullURL(req).toString() });
};

// The transfer target hosts by origin; each one starts an import of that name.
const transferImports: Record<string, string> = {
  "https://in-flight.tariboy.test": "in-flight",
  "https://ready.tariboy.test": "ready",
  "https://present.tariboy.test": "present",
  "https://conflict.tariboy.test": "conflict",
};

function startImport(req: FetchRequest) {
  const origin = fullURL(req).origin;
  if (
    (fixtureMode === "transfer" || fixtureMode === "transfer-cancel") &&
    origin === window.location.origin
  ) {
    recordTransferRequest(req);
    return envelope({ import_id: "local-import", ref: "reviewer:v3", digest: "local-digest" });
  }
  const target = transferImports[origin];
  if (!target)
    return envelope({ import_id: "browser-import", ref: "reviewer:v3", digest: "digest" });
  recordTransferRequest(req);
  return envelope({
    import_id: `${target}-import`,
    ref: "reviewer:v3",
    digest: `${target}-digest`,
  });
}

// An apply of a transfer import is recorded before it answers.
const recordedApply = (answer: () => Response | Promise<Response>) => (req: FetchRequest) => {
  recordTransferRequest(req);
  return answer();
};

function agentImage() {
  const current = activated
    ? { ref: "browser-built:latest", digest: "built-digest" }
    : { ref: "basic:latest", digest: "basic-digest" };
  return envelope({
    name: "worker",
    current,
    pending: {
      ref: activated ? "" : pendingRef,
      digest: activated ? "" : "built-digest",
      error: "",
    },
  });
}

const agentConfig = () =>
  envelope(
    activated ? { ...agentView, image: "browser-built:latest", digest: "built-digest" } : agentView,
  );

window.fetch = routeFetch(
  {
    "POST /api/images/validate": () =>
      envelope({
        valid: true,
        schema_version: 2,
        capabilities: ["loop"],
        template: {
          schema_version: 2,
          sha256: "template-sha",
          entries: [
            { kind: "runtime", runtime: "identity" },
            {
              kind: "file",
              source: "$CURRENT_VERSION_STORE/prompts/iteration-finish.md",
              category: "current_version_store",
              archive_path: "prompt/layers/001-iteration-finish.md",
              size: 42,
              sha256: "layer-sha",
            },
            { kind: "runtime", runtime: "context" },
          ],
        },
      }),
    "POST /api/images/build": ({ body }) => {
      window.__imageBuild = body;
      return envelope(operationStarted({ id: 1, title: "Build image browser-built:latest" }));
    },
    "* /api/images": () =>
      envelope({
        images: [
          {
            name: "reviewer",
            tag: "v3",
            bare: false,
            exportable: true,
            source_cwd: "/srv/images/reviewer",
            source_available: true,
          },
          {
            name: "browser-built",
            tag: "latest",
            bare: false,
            exportable: true,
            source_cwd: "/srv/images/browser-built",
            source_available: true,
          },
          { name: "basic", tag: "latest", bare: false, exportable: false },
          { name: "imported", tag: "v1", bare: false, exportable: true },
          {
            name: "missing",
            tag: "v1",
            bare: false,
            exportable: true,
            source_cwd: "/srv/images/missing",
            source_available: false,
          },
        ],
      }),
    "* /api/images/reviewer%3Av3/template": () =>
      envelope({
        schema_version: 2,
        sha256: "template-sha",
        entries: [
          { kind: "runtime", runtime: "identity" },
          { kind: "runtime", runtime: "context" },
        ],
      }),
    "* /api/images/reviewer%3Av3/provenance": () =>
      envelope({
        ref: "reviewer:v3",
        digest: "reviewer-digest",
        source_cwd: "/srv/images/reviewer",
        source_available: true,
      }),
    "* /api/images/reviewer%3Av3": () =>
      envelope({
        schema_version: 2,
        name: "reviewer",
        tag: "v3",
        digest: "reviewer-digest",
        built_at: "2026-08-17T00:00:00Z",
        parents: [],
        capabilities: [],
        requires_secrets: [],
        env: {},
        layers: [],
        prompt_template_sha256: "template-sha",
        // Taller than 320px at every width, with a table wider than a phone.
        role: {
          text: [
            "# Reviewer",
            "",
            "You review one pull request at a time.",
            "",
            "- Read the diff",
            "- Run the checks",
            "- Reply on GitHub",
            "- Ask before a scope change",
            "- Keep one branch",
            "- Name the failing test",
            "- Say what you changed",
            "",
            "| Step | Owner | Input | Output | Check | Notes |",
            "| --- | --- | --- | --- | --- | --- |",
            "| review | reviewer_agent | pull_request | review_comments | unit_tests | approved |",
            "",
            "Never merge.",
          ].join("\n"),
        },
      }),
    "* /api/images/reviewer%3Av3/export": (req) => {
      if (fullURL(req).origin === "https://source.tariboy.test") recordTransferRequest(req);
      return new Response(new Blob(["portable-image"]), {
        status: 200,
        headers: { "content-type": "application/gzip" },
      });
    },
    "POST /api/image-imports": startImport,
    "POST /api/image-imports/ready-import/apply": recordedApply(() =>
      envelope({ ref: "reviewer:v3" }),
    ),
    "POST /api/image-imports/local-import/apply": recordedApply(() =>
      envelope({ ref: "reviewer:v3" }),
    ),
    "POST /api/image-imports/in-flight-import/apply": recordedApply(
      () =>
        new Promise<Response>((resolve) => {
          window.__finishImageTransfer = () => resolve(envelope({ ref: "reviewer:v3" }));
        }),
    ),
    "POST /api/image-imports/present-import/apply": recordedApply(() =>
      envelope({ ref: "reviewer:v3", reused: true }),
    ),
    "POST /api/image-imports/conflict-import/apply": recordedApply(() =>
      failure(409, "target ref conflicts"),
    ),
    "POST /api/image-imports/browser-import/apply": ({ body }) => {
      window.__imageApplyRef = body.ref;
      return envelope({ ref: body.ref });
    },
    "POST /api/agents/worker/image": ({ body }) => {
      pendingRef = body.image;
      return envelope({
        name: "worker",
        current: { ref: "basic:latest", digest: "basic-digest" },
        pending: { ref: pendingRef, digest: "built-digest", error: "" },
      });
    },
    "* /api/agents/worker/image": agentImage,
    "* /api/agents/worker/secrets": () => envelope({ keys: [] }),
    "* /api/agents/worker/retention": () =>
      envelope({
        keep_iterations: 20,
        keep_days: 30,
        max_bytes: 0,
        override: { keep_iterations: 20, keep_days: 30, max_bytes: 0 },
        default: { keep_iterations: 0, keep_days: 0, max_bytes: 0 },
      }),
    "* /api/agents/worker": agentConfig,
    "* /api/agents/worker/*": agentConfig,
  },
  (req) => {
    throw new Error(`unexpected fixture request ${req.method} ${fullURL(req).toString()}`);
  },
);

export function AgentFixture() {
  const [generation, setGeneration] = useState(0);
  return (
    <AgentNameContext.Provider value="worker">
      <AgentStatusContext.Provider value={{ status: null, refresh: async () => {} }}>
        <button
          type="button"
          onClick={() => {
            activated = true;
            pendingRef = "";
            setGeneration((value) => value + 1);
          }}
        >
          Simulate next iteration
        </button>
        <div key={generation}>
          <AgentConfigurationTab refresh={() => {}} />
        </div>
      </AgentStatusContext.Provider>
    </AgentNameContext.Provider>
  );
}

const mode = fixtureMode;
if (mode === "transfer" || mode === "transfer-cancel") {
  localStorage.setItem("tariboy_daemons", JSON.stringify(fixtureTransferHosts));
  localStorage.setItem("tariboy_active_daemon", "source");
  for (const host of fixtureTransferHosts)
    sessionStorage.setItem(`tariboy_daemon_token_${host.id}`, `${host.id}-token`);
}
// The archive import and the Versions of each image the browser test inspects.
let content = (
  <>
    <ImageArchiveImport hostId="" onImported={() => {}} />
    {["reviewer", "imported", "missing"].map((name) => (
      <BuiltImages key={name} hostId="" imageName={name} />
    ))}
  </>
);
if (mode === "build")
  content = (
    <DaemonProvider>
      <LibraryImagesPage hostId="" />
    </DaemonProvider>
  );
if (mode === "detail")
  content = (
    <Routes>
      <Route path="/library/images/:name/:tag" element={<ImageLayout hostId="" />}>
        <Route index element={<ImageOverview />} />
        <Route path="template" element={<ImageTemplate />} />
      </Route>
    </Routes>
  );
if (mode === "agent")
  content = (
    <QueryClientProvider client={queryClient}>
      <AgentFixture />
    </QueryClientProvider>
  );
if (mode === "transfer" || mode === "transfer-cancel")
  content = (
    <DaemonProvider>
      <BuiltImages hostId="source" imageName="reviewer" />
    </DaemonProvider>
  );
createRoot(document.getElementById("root")!).render(
  <MemoryRouter initialEntries={mode === "detail" ? ["/library/images/reviewer/v3"] : ["/"]}>
    {/* The local daemon serves every mode; the DaemonProvider modes mount their own. */}
    <ApiProvider target={null}>
      <main className={mode === "build" ? "h-screen overflow-hidden" : "p-4"}>{content}</main>
    </ApiProvider>
    <Toaster richColors />
  </MemoryRouter>,
);
