import { createStore, useStore } from "zustand";
import type { PreferenceOptions } from "@tariboy/ui-sdk";
import type { SetStateAction } from "react";

export function createPreferences(persist: boolean) {
  const values = createStore<Record<string, unknown>>(() => ({}));
  function clear(id: string) {
    values.setState(
      Object.fromEntries(
        Object.entries(values.getState()).filter(
          ([k]) => JSON.parse(k)[0] !== id,
        ),
      ),
      true,
    );
  }
  function useValue<T>(
    workspace: string,
    profile: string | undefined,
    owner: string,
    key: string,
    initial: T,
    options: PreferenceOptions,
  ) {
    const { scope } = options;
    const id = scope === "server" ? options.serverId : null;
    const name = JSON.stringify([
      id,
      owner,
      scope,
      scope === "server" ? profile : scope === "workspace" ? workspace : null,
      key,
    ]);
    const storageKey = "tariboy.preference." + name;
    const save = persist && scope !== "server";
    function read() {
      if (Object.hasOwn(values.getState(), name))
        return values.getState()[name] as T;
      if (save) {
        try {
          const stored = localStorage.getItem(storageKey);
          if (stored !== null) return JSON.parse(stored) as T;
        } catch {
          /* Storage may be disabled. */
        }
      }
      return initial;
    }
    const current = useStore(values, (s) => s[name]);
    const value = current === undefined ? read() : (current as T);
    return [
      value,
      (action: SetStateAction<T>) => {
        if (scope === "server" && !profile) return;
        const next =
          typeof action === "function"
            ? (action as (previous: T) => T)(read())
            : action;
        values.setState({ [name]: next });
        if (save) {
          try {
            localStorage.setItem(storageKey, JSON.stringify(next));
          } catch {
            /* Keep the value in memory. */
          }
        }
      },
    ] as [T, (action: SetStateAction<T>) => void];
  }
  return { clear, useValue };
}
