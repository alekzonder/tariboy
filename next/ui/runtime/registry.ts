import type {
  AttentionSource,
  WorkspaceContext,
  Navigation,
  Command,
  SearchSource,
  Notification,
  Dispose,
  Screen,
  UiModule,
  Widget,
} from "@tariboy/ui-sdk";

import type { Requirements } from "./modules/catalog";

type Entry = { owner: string; key: number };
export type RegisteredWidget = Widget & Entry & { slot: string };
export type RegisteredScreen = Screen &
  Entry & {
    pattern: string;
    parameters: number;
  };
export type Registry = ReturnType<typeof createRegistry>;

export function createRegistry() {
  const modules = new Map<string, Requirements | undefined>();
  const commands = new Map<string, Command & Entry>();
  const pending = new Set<{ owner: string; current: () => boolean }>();
  let invocation = 0;
  const search = new Map<string, SearchSource & Entry>();
  const attention = new Map<string, AttentionSource & Entry>();
  type Notice = Notification & Entry & { time: number };
  let toasts: Notice[] = [];
  let recent: Omit<Notice, "action">[] = [];
  const screens = new Map<string, RegisteredScreen>();
  const widgets = new Map<string, RegisteredWidget>();
  const listeners = new Set<Dispose>();
  let version = 0;
  let key = 0;
  function notify() {
    version++;
    listeners.forEach((listener) => listener());
  }

  function dismiss(id: number) {
    if (!toasts.some((t) => t.key === id)) return;
    toasts = toasts.filter((t) => t.key !== id);
    notify();
  }
  function publish(owner: string, value: Notification, active = true) {
    const { action, ...summary } = value;
    const event = { ...summary, owner, key: key++, time: Date.now() };
    const different = (t: Omit<Notice, "action">) =>
      t.owner !== owner || t.message !== event.message || t.type !== event.type;
    if (value.display !== "recent")
      toasts = [{ ...event, action }, ...toasts.filter(different)].slice(0, 3);
    if (value.display !== "toast") {
      const repeat =
        value.display !== "recent" &&
        recent[0] &&
        !different(recent[0]) &&
        recent[0].detail === event.detail &&
        event.time - recent[0].time < 4000;
      recent = [event, ...recent.slice(repeat ? 1 : 0, 19)];
    }
    if (active) notify();
    return () => dismiss(event.key);
  }
  async function invoke(
    command: Command & Entry,
    context: WorkspaceContext,
    navigation: Navigation,
    active: () => boolean,
  ) {
    const token = ++invocation;
    const { owner } = command;
    const current = () =>
      token === invocation && commands.get(command.id) === command && active();
    const call = { owner, current };
    pending.add(call);
    try {
      await command.execute(
        context,
        {
          ...navigation,
          open(...args) {
            if (pending.has(call) && current()) navigation.open(...args);
          },
        },
        {
          toast(value) {
            if (pending.has(call) && current()) publish(owner, value);
          },
        },
      );
      return current();
    } catch (error) {
      if (current()) throw error;
      return false;
    } finally {
      pending.delete(call);
    }
  }

  function register(
    { id: owner, activate }: UiModule,
    apis?: Requirements,
  ): Dispose {
    if (!/^[\w-]+$/.test(owner) || modules.has(owner))
      throw new Error("Invalid or duplicate module " + owner);
    modules.set(owner, apis);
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
      for (const call of pending)
        if (call.owner === owner) pending.delete(call);
      toasts = toasts.filter((t) => t.owner !== owner);
      recent = recent.filter((t) => t.owner !== owner);
      notify();
      cleanup?.();
    }

    function registerScreen(screen: Screen) {
      const parts = screen.path.split("/");
      const pattern = parts
        .map((part) => (part.startsWith(":") ? ":" : part))
        .join("/");
      for (const other of screens.values()) {
        if (
          other.owner === owner &&
          other.scope === screen.scope &&
          other.pattern === pattern
        )
          throw new Error("Duplicate screen route " + screen.path);
      }
      const parameters = parts.filter((part) => part.startsWith(":")).length;
      return add(screens, { ...screen, pattern, parameters });
    }

    try {
      cleanup = activate({
        commands: { register: (entry) => add(commands, entry) },
        search: { register: (entry) => add(search, entry) },
        attention: { register: (entry) => add(attention, entry) },
        notifications: {
          toast(value) {
            if (phase === "disposed") return;
            // An activation-level toast has no invocation ID. Avoid attributing a stale reply to the current context.
            for (const call of pending)
              if (call.owner === owner && !call.current()) return;
            publish(owner, value, phase === "active");
          },
        },
        screens: { register: registerScreen },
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
    invoke,
    commands: () => [...commands.values()],
    search: () => [...search.values()],
    attention: () => [...attention.values()],
    publish,
    dismiss,
    toasts: () => toasts,
    recent: () => recent,
    clearNotifications() {
      if (!toasts.length && !recent.length) return;
      toasts = [];
      recent = [];
      notify();
    },
    requirements: (id: string) => modules.get(id),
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
