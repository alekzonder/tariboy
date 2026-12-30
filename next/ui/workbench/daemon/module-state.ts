import { useEffect, useReducer, useRef } from "react";
import { createStore } from "zustand/vanilla";
import { compatible, type RpcClient } from "@tariboy/client";
import {
  createCoreClient,
  type DaemonModuleSettingsResult as Snapshot,
} from "@tariboy/core-client";
import { useWorkbench } from "../../runtime/provider";
import { failure, type Issue } from "./state";
import type { Values } from "./config";

export type Module = NonNullable<Snapshot["modules"]>[number];
type Edit = { changes: Values; pending?: boolean; notice?: string };
type State = {
  snapshot?: Snapshot;
  edits: Map<string, Edit>;
  busy?: string;
  issue?: Issue;
};
const profiles = new WeakMap<RpcClient, ReturnType<typeof createModules>>();

function createModules(rpc: RpcClient) {
  const client = createCoreClient(rpc);
  const store = createStore<State>(() => ({ edits: new Map() }));
  const set = store.setState;
  function edit(name: string, patch: Partial<Edit>) {
    const edits = new Map(store.getState().edits);
    edits.set(name, { changes: {}, ...edits.get(name), ...patch });
    set({ edits });
  }
  async function request(
    ...[action, module]: ["read"] | ["save" | "restart", Module]
  ) {
    const { snapshot, edits, busy, issue } = store.getState();
    if (busy) return;
    if (
      action !== "read" &&
      (!snapshot ||
        !snapshot.modules?.includes(module) ||
        (issue && issue !== "save" && issue !== "restart"))
    )
      return;
    set({ busy: action, issue: undefined });
    try {
      if (action === "read") {
        const data = await client.daemon.moduleSettings({});
        // Only carry visible, still-editable keys across a refresh.
        const next = new Map<string, Edit>();
        for (const m of data.modules ?? []) {
          const previous = edits.get(m.name);
          if (!previous || m.unavailable) continue;
          const changes = Object.fromEntries(
            (m.fields ?? [])
              .filter(
                (f) =>
                  Object.hasOwn(previous.changes, f.key) &&
                  previous.changes[f.key] !== f.value,
              )
              .map((f) => [f.key, previous.changes[f.key]]),
          );
          next.set(m.name, {
            changes,
            pending:
              previous.pending &&
              snapshot?.instance === data.instance &&
              m.enabled,
          });
        }
        set({ snapshot: data, edits: next });
      } else if (snapshot && action === "save") {
        const name = module.name;
        const changes = edits.get(name)?.changes;
        if (!changes || !Object.keys(changes).length) return;
        const data = await client.daemon.configureModule({
          instance: snapshot.instance,
          name,
          revision: module.revision,
          changes,
        });
        const saved = data.modules?.find((m) => m.name === name);
        if (!saved || data.instance !== snapshot.instance) throw new Error();
        set({
          snapshot: {
            ...snapshot,
            modules:
              snapshot.modules?.map((m) => (m.name === name ? saved : m)) ?? [],
          },
        });
        edit(saved.name, {
          changes: {},
          pending: saved.enabled,
          notice: "Changes saved.",
        });
      } else {
        await client.core.module.restart({ name: module.name });
        edit(module.name, { pending: false, notice: "Module restarted." });
      }
    } catch (error) {
      const reason = failure(action, error);
      if (reason === "denied") set({ snapshot: undefined, edits: new Map() });
      set({ issue: reason });
    } finally {
      set({ busy: undefined });
    }
  }
  return { store, request, edit };
}

export type ModuleStore = ReturnType<typeof createModules>;
export function useModuleSettings(scope: { id: string }[]) {
  const { model } = useWorkbench();
  const states = model.connections.states.getState();
  const visible = useRef(new Set<ModuleStore>());
  const [, notify] = useReducer((n) => n + 1, 0);
  const sources = new Map<string, ModuleStore>();
  for (const { id } of scope) {
    const profile = model.connections.localProfile(id);
    const state = states[id];
    if (
      !profile ||
      profile.id !== state?.profileId ||
      (!profile.identity && profile.transport) ||
      !compatible(state.apis.core, "1.18.0")
    )
      continue;
    let source = profiles.get(profile.rpc);
    if (!source) {
      source = createModules(profile.rpc);
      profiles.set(profile.rpc, source);
    }
    sources.set(id, source);
  }
  const key = JSON.stringify(
    [...sources.keys()].map((id) => [
      id,
      states[id].profileId,
      states[id].status,
    ]),
  );
  useEffect(() => {
    const connected = new Set<ModuleStore>();
    const subscriptions = Array.from(sources, ([id, source]) => {
      const stop = source.store.subscribe(notify);
      const { edits } = source.store.getState();
      if (states[id].status === "connected") {
        connected.add(source);
        // Keep the destination editable while narrowing All settings to a result.
        if (
          !visible.current.has(source) &&
          ![...edits.values()].some((e) => Object.keys(e.changes).length)
        )
          void source.request("read");
      }
      return stop;
    });
    visible.current = connected;
    return () => subscriptions.forEach((stop) => stop());
  }, [key]);
  return sources;
}
