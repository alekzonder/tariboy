import type { Dispose } from "@tariboy/ui-sdk";
import type { Registry } from "../registry";
import type { Workspaces } from "../workspaces";
import { accepts, validate, type Manifest } from "./catalog";
import { importModule, shared } from "./shared";

export type ModuleStatus = {
  messages: string[];
  reload: boolean;
  refreshFailed: boolean;
};
type Runtime = Registry & {
  model: Workspaces;
  report(status: ModuleStatus): void;
};
type Activation = {
  manifest: Manifest;
  dispose?: Dispose;
  failed?: "import" | "activation";
};

export function startModules(runtime: Runtime): Dispose {
  const { model, report } = runtime;
  const active = new Map<string, Activation>();
  const loaded = new Map<string, string>();
  let catalog = new Map<string, Manifest>();
  let warnings: string[] = [];
  let offline = false;
  let request: AbortController | undefined;

  function remove(id: string) {
    const current = active.get(id);
    active.delete(id);
    try {
      current?.dispose?.();
    } catch {
      warnings.push("Could not clean up " + id + ".");
    }
  }

  async function activate(current: Activation) {
    const { manifest } = current;
    const { id, digest, entry, styles = [] } = manifest;
    const links: HTMLLinkElement[] = [];
    let phase: "import" | "activation" = "import";
    try {
      const factory = await importModule(location.origin + entry);
      if (active.get(id) !== current) return;
      phase = "activation";
      const module = factory.create(shared);
      if (module.id !== id) throw new Error("Module ID mismatch");
      for (const path of styles) {
        const link = document.createElement("link");
        link.rel = "stylesheet";
        link.href = location.origin + path;
        links.push(link);
        document.head.append(link);
      }
      const unregister = runtime.register(module, manifest.apis);
      loaded.set(id, digest);
      current.dispose = () => {
        links.forEach((link) => link.remove());
        unregister();
      };
    } catch {
      if (active.get(id) !== current) return;
      links.forEach((link) => link.remove());
      current.failed = phase;
      reconcile();
    }
  }

  function reconcile() {
    const { groups, active: workspace, servers } = model.store.getState();
    const ids = groups.find((group) => group.id === workspace)!.serverIds;
    const states = model.connections.states.getState();
    const messages = [...warnings];
    let reload = false;
    for (const [id, current] of active) {
      if (current.manifest.digest !== catalog.get(id)?.digest) remove(id);
    }
    for (const [id, manifest] of catalog) {
      if (loaded.has(id) && loaded.get(id) !== manifest.digest) {
        messages.push("Reload to update " + id + ".");
        reload = true;
        continue;
      }
      const eligible = ids.filter((key) => accepts(manifest.apis, states[key]));
      for (const server of servers) {
        if (
          ids.includes(server.id) &&
          states[server.id]?.status === "connected" &&
          !eligible.includes(server.id)
        )
          messages.push(
            id + " requires compatible APIs on " + server.name + ".",
          );
      }
      const current = active.get(id);
      if (!eligible.length && Object.keys(manifest.apis.required).length) {
        // Keep registered routes while disconnected, but revoke unfinished imports.
        if (current && !current.dispose && !current.failed) remove(id);
        continue;
      }
      if (current?.failed) {
        messages.push("Could not activate " + id + ".");
        reload = true;
      }
      if (current) continue;
      if (runtime.hasModule(id)) {
        messages.push("Duplicate UI module " + id + ".");
        continue;
      }
      const next = { manifest };
      active.set(id, next);
      void activate(next);
    }
    report({
      messages: [...new Set(messages)],
      reload,
      refreshFailed: offline,
    });
  }

  async function refresh() {
    request?.abort();
    request = new AbortController();
    const { signal } = request;
    try {
      const response = await fetch("/ui/modules", {
        signal,
        cache: "no-store",
        redirect: "error",
        mode: "same-origin",
      });
      if (!response.ok) {
        // Development previews can serve just the application without a catalog.
        if (response.status === 404 && !catalog.size) return;
        throw new Error("Catalog unavailable");
      }
      const entries = await response.json();
      if (signal.aborted) return;
      if (!Array.isArray(entries)) throw new Error("Invalid catalog");
      const next = new Map<string, Manifest>();
      const seen = new Set<string>();
      warnings = [];
      for (const item of entries) {
        const error = validate(item);
        if (error) warnings.push(error);
        else if (seen.has(item.id)) {
          warnings.push("Duplicate UI module " + item.id + ".");
          next.delete(item.id);
        } else {
          seen.add(item.id);
          next.set(item.id, item);
        }
      }
      catalog = next;
      offline = false;
      // Only a failed fetch is safe to retry. Activation may have run user code.
      for (const [id, current] of active)
        if (current.failed === "import") remove(id);
    } catch {
      if (signal.aborted) return;
      offline = true;
    }
    reconcile();
  }

  function visible() {
    if (!document.hidden) void refresh();
  }
  const workspace = model.store.subscribe(reconcile);
  const connections = model.connections.states.subscribe(reconcile);
  const timer = window.setInterval(visible, 30_000);
  window.addEventListener("focus", visible);
  document.addEventListener("visibilitychange", visible);
  void refresh();
  return () => {
    request?.abort();
    window.clearInterval(timer);
    window.removeEventListener("focus", visible);
    document.removeEventListener("visibilitychange", visible);
    workspace();
    connections();
    for (const id of active.keys()) remove(id);
  };
}
