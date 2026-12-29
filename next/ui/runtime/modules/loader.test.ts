import { afterEach, expect, test, vi } from "vitest";
import { createRegistry } from "../registry";
import { createWorkspaces } from "../workspaces";
import { startModules } from "./loader";
import { importModule } from "./shared";

vi.mock("./shared", () => ({ shared: {}, importModule: vi.fn() }));

const digest = "f".repeat(64);
const prefix = "/ui/modules/sample/" + digest + "/";
const sample = {
  id: "sample",
  version: "1",
  digest,
  sdk: "0.1.0",
  entry: prefix + "index.js",
  styles: [prefix + "style.css"],
  apis: { required: { core: "1.1.0", api: "2.0.0" }, optional: {} },
};

const load = vi.mocked(importModule);
afterEach(() => {
  vi.resetAllMocks();
  vi.unstubAllGlobals();
});

test("validates the catalog before import and verifies the returned ID before activation", async () => {
  const runtime = createRegistry();
  const model = createWorkspaces({ servers: [] });
  const report = vi.fn();
  const entry = { ...sample, apis: { required: {}, optional: {} } };
  const invalid = [
    {
      id: "core",
      entry: "/ui/modules/core/" + digest + "/index.js",
      styles: [],
    },
    { entry: prefix + "../outside.js" },
    { styles: ["//example.org/sample.css"] },
    { entry: prefix + "a%2fb.js" },
    { entry: "https://example.org" + entry.entry },
    { sdk: "0.3.0" },
    { apis: { required: { api: "1" }, optional: {} } },
  ];
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  for (const change of invalid) {
    fetch.mockResolvedValueOnce(Response.json([{ ...entry, ...change }]));
    report.mockClear();
    const stop = startModules({ ...runtime, model, report });
    await vi.waitFor(() => expect(report).toHaveBeenCalled());
    stop();
  }
  expect(load).not.toHaveBeenCalled();
  const activate = vi.fn();
  load.mockResolvedValue({ create: () => ({ id: "other", activate }) });
  fetch.mockResolvedValueOnce(Response.json([entry]));
  const stop = startModules({ ...runtime, model, report });
  await vi.waitFor(() => expect(load).toHaveBeenCalledOnce());
  expect(activate).not.toHaveBeenCalled();
  expect(report).toHaveBeenLastCalledWith(
    expect.objectContaining({ reload: true }),
  );
  expect(document.head.querySelector("link")).toBeNull();
  stop();
});

test("requires every API on the same target, cleans up and asks before changing code", async () => {
  const runtime = createRegistry();
  const model = createWorkspaces({
    servers: ["b", "c"].map((id) => ({
      id,
      name: id,
      mode: "local",
      url: "http://localhost",
    })),
  });
  const states = model.connections.states;
  states.setState({
    b: { status: "connected", apis: { core: "1.2.0" } },
    c: { status: "connected", apis: { api: "2.1.0" } },
  });
  const dispose = vi.fn();
  const activate = vi.fn(() => dispose);
  load.mockResolvedValue({ create: () => ({ id: "sample", activate }) });
  const fetch = vi.fn().mockResolvedValueOnce(Response.json([sample]));
  vi.stubGlobal("fetch", fetch);
  const report = vi.fn();
  const stop = startModules({ ...runtime, model, report });
  await vi.waitFor(() => expect(report).toHaveBeenCalled());
  expect(load).not.toHaveBeenCalled();
  states.setState({
    b: { status: "connected", apis: { core: "1.3.0", api: "2.0.0" } },
  });
  await vi.waitFor(() => expect(runtime.hasModule("sample")).toBe(true));
  states.setState({
    c: { status: "connected", apis: { core: "1.3.0", api: "2.0.0" } },
  });
  const second = model.addGroup("Second");
  model.include(second, "c", true);
  model.select(second);
  states.setState({ b: { status: "offline", apis: {} } });
  const connected = states.getState().c;
  states.setState({ c: { status: "offline", apis: {} } });
  expect(runtime.hasModule("sample")).toBe(true);
  expect(dispose).not.toHaveBeenCalled();
  states.setState({ c: connected });
  expect(activate).toHaveBeenCalledOnce();
  expect(document.head.querySelector('link[rel="stylesheet"]')).toBeTruthy();
  const updated = JSON.stringify([sample]).replaceAll(digest, "a".repeat(64));
  fetch.mockResolvedValueOnce(new Response(updated));
  window.dispatchEvent(new Event("focus"));
  await vi.waitFor(() => expect(dispose).toHaveBeenCalledOnce());
  expect(runtime.hasModule("sample")).toBe(false);
  expect(report).toHaveBeenLastCalledWith(
    expect.objectContaining({ reload: true }),
  );
  expect(document.head.querySelector("link")).toBeNull();
  expect(load).toHaveBeenCalledOnce();
  stop();
});

test("revoked imports cannot activate after a workspace change", async () => {
  const model = createWorkspaces({
    servers: [{ id: "b", name: "B", mode: "local", url: "http://localhost" }],
  });
  model.connections.states.setState({
    b: { status: "connected", apis: { core: "1.1.0", api: "2.0.0" } },
  });
  const other = model.addGroup("Other");
  const runtime = createRegistry();
  const report = vi.fn();
  const pending =
    Promise.withResolvers<Awaited<ReturnType<typeof importModule>>>();
  load.mockReturnValue(pending.promise);
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValueOnce(Response.json([sample])),
  );
  const stop = startModules({ ...runtime, model, report });
  await vi.waitFor(() => expect(load).toHaveBeenCalledOnce());
  model.select(other);
  const create = vi.fn();
  pending.resolve({ create });
  await pending.promise;
  expect(create).not.toHaveBeenCalled();
  expect(runtime.hasModule(sample.id)).toBe(false);
  stop();
});

test("failed script loads can recover on a later successful refresh of the same digest", async () => {
  const model = createWorkspaces({ servers: [] });
  const runtime = createRegistry();
  const report = vi.fn();
  const entry = { ...sample, apis: { required: {}, optional: {} } };
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json([entry])),
  );
  const activate = vi.fn();
  load
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({ create: () => ({ id: entry.id, activate }) });
  const stop = startModules({ ...runtime, model, report });
  await vi.waitFor(() =>
    expect(report).toHaveBeenLastCalledWith(
      expect.objectContaining({ messages: ["Could not activate sample."] }),
    ),
  );
  model.addGroup("Other");
  expect(load).toHaveBeenCalledOnce();
  window.dispatchEvent(new Event("focus"));
  await vi.waitFor(() => expect(runtime.hasModule(entry.id)).toBe(true));
  expect(activate).toHaveBeenCalledOnce();
  expect(report).toHaveBeenLastCalledWith({
    messages: [],
    reload: false,
    refreshFailed: false,
  });
  stop();
});

test("hosts before typed slots reject the Library extension", async () => {
  const manifest = await import("../../../modules/library/ui/manifest.json");
  const { compatible } = await import("@tariboy/client");
  expect(compatible("0.1.0", manifest.sdk)).toBe(false);
});

test("clears the refresh warning when the catalog is available again", async () => {
  const model = createWorkspaces({ servers: [] });
  const report = vi.fn();
  vi.stubGlobal(
    "fetch",
    vi
      .fn()
      .mockResolvedValueOnce(new Response(null, { status: 503 }))
      .mockResolvedValueOnce(Response.json([])),
  );
  const stop = startModules({ ...createRegistry(), model, report });
  try {
    await vi.waitFor(() =>
      expect(report).toHaveBeenLastCalledWith({
        refreshFailed: true,
        messages: [],
        reload: false,
      }),
    );
    window.dispatchEvent(new Event("focus"));
    await vi.waitFor(() =>
      expect(report).toHaveBeenLastCalledWith({
        refreshFailed: false,
        messages: [],
        reload: false,
      }),
    );
  } finally {
    stop();
  }
});
