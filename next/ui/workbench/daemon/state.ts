import {
  createCoreClient,
  type DaemonSettingsResult,
} from "@tariboy/core-client";
import { RpcError, type RpcClient } from "@tariboy/client";
import { createStore } from "zustand/vanilla";
import { defaults, settings, type Values } from "./config";

export type State = {
  snapshot?: DaemonSettingsResult;
  changes: Values;
  busy?: string;
  notice?: string;
  error?: string;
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

export function values(raw: Values | null): Values {
  const result = { ...defaults };
  for (const { key, initial } of settings) {
    const v = raw?.[key];
    if (v === undefined) continue;
    if (key === "mode") result.mode = v || "legacy";
    else if (key === "logging.level") result[key] = v.toLowerCase() || "info";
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
  async function request(
    action: "read" | "save" | "reload" | "restart",
    changes?: Values,
  ) {
    const { snapshot, busy } = store.getState();
    if (busy && !(busy === "restart" && action === "read")) return;
    const target = {
      instance: snapshot?.instance ?? "",
      revision: snapshot?.revision ?? "",
    };
    set({
      busy: action,
      error: undefined,
      dialog: undefined,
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
        busy: undefined,
        notice,
        ...(action === "save" ? { changes: {} } : {}),
      });
    } catch (error) {
      const denied = error instanceof RpcError && error.code === -32003;
      set({
        busy: undefined,
        error:
          error instanceof RpcError
            ? error.message
            : action === "read"
              ? "Could not read settings. Check the connection."
              : "Response lost. Check the server before trying again.",
        ...(denied ? { snapshot: undefined, changes: {} } : {}),
      });
    }
  }
  return { store, request, api };
}
