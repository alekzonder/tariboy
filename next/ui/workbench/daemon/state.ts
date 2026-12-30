import {
  createCoreClient,
  type DaemonSettingsResult,
} from "@tariboy/core-client";
import { RpcError, type RpcClient } from "@tariboy/client";
import { createStore } from "zustand/vanilla";
import { defaults, settings, type Values } from "./config";

type Action = "read" | "save" | "reload" | "restart";
export type Issue =
  Action | "denied" | "conflict" | "unknown" | "connection" | "timeout";

export function failure(action: Action, error: unknown): Issue {
  if (error instanceof RpcError) {
    if (error.code === -32003) return "denied";
    if (error.code === -32001) return "conflict";
    return action;
  }
  if (action !== "read") return "unknown";
  return (error instanceof Error || error instanceof DOMException) &&
    error.name === "TimeoutError"
    ? "timeout"
    : "connection";
}

export type State = {
  snapshot?: DaemonSettingsResult;
  changes: Values;
  busy?: string;
  notice?: string;
  error?: Issue;
  dialog?: string;
};

// Keep drafts in memory for the lifetime of a verified profile, including across workspaces.
const profiles = new WeakMap<RpcClient, ReturnType<typeof createSettings>>();
export function settingsFor(rpc: RpcClient) {
  let store = profiles.get(rpc);
  if (!store) {
    store = createSettings(rpc);
    profiles.set(rpc, store);
  }
  return store;
}

export function values(raw: Values | null, resolved?: Values): Values {
  const result = { ...(resolved ?? defaults) };
  for (const { key, initial, options } of settings) {
    const v = raw?.[key];
    if (v === undefined) continue;
    if (key === "mode") result.mode = v || "legacy";
    else if (options) result[key] = v.toLowerCase() || initial;
    else if (resolved) result[key] = v;
    else if (
      v === "0s" ||
      (!v && initial) ||
      (v === "0" && /(_days|\.max_files)$/.test(key))
    )
      result[key] = initial;
    else result[key] = v;
  }
  return result;
}

function createSettings(rpc: RpcClient) {
  const api = createCoreClient(rpc).daemon;
  const store = createStore<State>(() => ({ changes: {} }));
  const set = store.setState;
  let generation = 0;
  function deny() {
    generation++;
    set({
      snapshot: undefined,
      changes: {},
      dialog: undefined,
      busy: undefined,
      error: "denied",
      notice: undefined,
    });
  }
  async function request(action: Action, changes?: Values) {
    const { snapshot, busy, error, dialog } = store.getState();
    if (action !== "read" && (!snapshot || (error && error !== "save"))) return;
    if (busy && !(busy === "restart" && action === "read")) return;
    const started = generation;
    const target = {
      instance: snapshot?.instance ?? "",
      revision: snapshot?.revision ?? "",
    };
    set({
      busy: action,
      dialog: action === "save" ? dialog : undefined,
      notice: undefined,
    });
    try {
      if (action === "restart") {
        await api.restart(target);
        return;
      }
      const data =
        action === "save"
          ? await api.configure({ ...target, changes: changes! })
          : action === "reload"
            ? await api.reload(target)
            : await api.settings({});
      // A concurrent log request can revoke access while this call is pending.
      if (started !== generation) return;
      const restarted = snapshot && snapshot.instance !== data.instance;
      if (busy === "restart" && !restarted) {
        set({ busy: "restart" });
        return;
      }
      const notice =
        action === "save"
          ? "Changes saved."
          : action === "reload"
            ? "Configuration reloaded."
            : restarted
              ? "Daemon restarted."
              : undefined;
      set({
        snapshot: data,
        error: undefined,
        dialog: undefined,
        busy: undefined,
        notice,
        ...(action === "save" ? { changes: {} } : {}),
      });
    } catch (error) {
      if (started !== generation) return;
      const issue = failure(action, error);
      if (issue === "denied") return deny();
      set({
        busy: undefined,
        error: issue,
        dialog: issue === "save" ? dialog : undefined,
      });
    }
  }
  return { store, request, api, deny };
}
