import { createStore, useStore } from "zustand";
import type { PreferenceOptions } from "@tariboy/ui-sdk";
import { useEffect, useState, type SetStateAction } from "react";
import { readDraft, writeDraft, updateDraft, clearDrafts } from "./drafts";

type DraftChange = {
  apply: ((previous: string) => string) & {
    canRetry?: (current: string) => boolean;
  };
};
type Preference = { value: unknown; pending?: DraftChange[] };

// Closing the document can abort even a queued IndexedDB write.
function savingDraft<T>(write: Promise<T>) {
  const warn = (event: BeforeUnloadEvent) => event.preventDefault();
  window.addEventListener("beforeunload", warn);
  return write.finally(() => window.removeEventListener("beforeunload", warn));
}

export function createPreferences(
  persist: boolean,
  currentProfile: (id: string) => { id: string; scope?: string[] } | undefined,
  warn: () => void,
) {
  // Entry identity distinguishes edits that produce the same optimistic value.
  const values = createStore<Record<string, Preference>>(() => ({}));
  async function clear(id: string, prefix?: string[]) {
    values.setState(
      Object.fromEntries(
        Object.entries(values.getState()).filter(
          ([k]) => JSON.parse(k)[0] !== id,
        ),
      ),
      true,
    );
    if (persist && prefix) await savingDraft(clearDrafts(prefix)).catch(warn);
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
    const prefix =
      scope === "server" &&
      options.draft &&
      typeof initial === "string" &&
      profile
        ? currentProfile(options.serverId)?.scope
        : undefined;
    const [restored, markRestored] = useState<string>();
    useEffect(() => {
      if (!id || !prefix || Object.hasOwn(values.getState(), name)) return;
      let active = true;
      void readDraft([...prefix, owner, key])
        .then((text) => {
          if (
            active &&
            text !== undefined &&
            currentProfile(id)?.id === profile &&
            !Object.hasOwn(values.getState(), name)
          )
            values.setState({ [name]: { value: text } });
        })
        .catch(warn)
        .finally(() => {
          if (active) markRestored(name);
        });
      return () => {
        active = false;
      };
    }, [name, prefix, owner, key, id, profile]);
    function read() {
      if (Object.hasOwn(values.getState(), name))
        return values.getState()[name].value as T;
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
    const current = useStore(values, (s) => s[name]?.value);
    const value = current === undefined ? read() : (current as T);
    return [
      value,
      (action: SetStateAction<T>) => {
        if (
          scope === "server" &&
          (!profile || currentProfile(options.serverId)?.id !== profile)
        )
          return;
        const next =
          typeof action === "function"
            ? (action as (previous: T) => T)(read())
            : action;
        const edit: Preference = { value: next };
        if (id && prefix && typeof next === "string") {
          const draftKey = [...prefix, owner, key];
          if (typeof action === "function") {
            const pending = values.getState()[name]?.pending ?? [];
            edit.pending = pending;
            const change = { apply: action as DraftChange["apply"] };
            pending.push(change);
            // IndexedDB orders these writes before any later profile cleanup.
            const write = updateDraft(draftKey, (previous) =>
              pending
                .slice(0, pending.indexOf(change) + 1)
                .reduce((text, entry) => {
                  if (
                    entry !== change &&
                    entry.apply.canRetry?.(previous) === false
                  ) {
                    pending.splice(pending.indexOf(entry), 1);
                    return text;
                  }
                  return entry.apply(text);
                }, previous),
            );
            void savingDraft(write)
              .then((text) => {
                pending.splice(0, pending.indexOf(change) + 1);
                if (
                  values.getState()[name] === edit &&
                  currentProfile(id)?.id === profile
                )
                  values.setState({ [name]: { value: text } });
              })
              .catch(warn);
          } else void savingDraft(writeDraft(draftKey, next)).catch(warn);
        }
        values.setState({ [name]: edit });
        if (save) {
          try {
            localStorage.setItem(storageKey, JSON.stringify(next));
          } catch {
            /* Keep the value in memory. */
          }
        }
      },
      !!prefix && current === undefined && restored !== name,
    ] as [T, (action: SetStateAction<T>) => void, boolean];
  }
  return { clear, useValue };
}
