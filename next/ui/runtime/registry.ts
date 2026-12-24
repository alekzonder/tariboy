import type { Dispose, Screen, UiModule, Widget } from "@tariboy/ui-sdk";

type Entry = { owner: string; key: number };
export type RegisteredScreen = Screen & Entry;
export type Registry = ReturnType<typeof createRegistry>;

export function createRegistry() {
  const modules = new Set<string>();
  const screens = new Map<string, RegisteredScreen>();
  const widgets = new Map<string, Widget & Entry & { slot: string }>();
  const listeners = new Set<Dispose>();
  let version = 0;
  let key = 0;
  function notify() {
    version++;
    listeners.forEach((listener) => listener());
  }

  function register({ id: owner, activate }: UiModule): Dispose {
    if (!/^[\w-]+$/.test(owner) || modules.has(owner))
      throw new Error("Invalid or duplicate module " + owner);
    modules.add(owner);
    const owned = new Set<Dispose>();
    let phase: "activating" | "active" | "disposed" = "activating";
    let cleanup: Dispose | void;

    function add<T extends { id: string }>(
      entries: Map<string, T & Entry>,
      entry: T,
    ): Dispose {
      const id = owner + "." + entry.id;
      if (phase === "disposed" || !entry.id || entries.has(id))
        throw new Error("Invalid registration " + id);
      entries.set(id, { ...entry, id, owner, key: key++ });
      const remove = () => {
        if (!owned.delete(remove)) return;
        entries.delete(id);
        if (phase === "active") notify();
      };
      owned.add(remove);
      if (phase === "active") notify();
      return remove;
    }

    function dispose() {
      if (phase === "disposed") return;
      phase = "disposed";
      owned.forEach((remove) => remove());
      modules.delete(owner);
      notify();
      cleanup?.();
    }

    try {
      cleanup = activate({
        screens: { register: (screen) => add(screens, screen) },
        slots: {
          register: (slot, widget) => add(widgets, { ...widget, slot }),
        },
      });
    } catch (error) {
      dispose();
      throw error;
    }
    phase = "active";
    notify();
    return dispose;
  }

  return {
    register,
    hasModule: (id: string) => modules.has(id),
    screens: () => [...screens.values()],
    widgets: (slot: string) =>
      [...widgets.values()]
        .filter((widget) => widget.slot === slot)
        .sort(
          (a, b) => (a.order ?? 0) - (b.order ?? 0) || (a.id < b.id ? -1 : 1),
        ),
    snapshot: () => version,
    subscribe(listener: Dispose) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}
