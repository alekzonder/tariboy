import { createStore, useStore } from "zustand";
import type { PreferenceOptions } from "@tariboy/ui-sdk";
import { useEffect, type SetStateAction } from "react";
import { readDraft, writeDraft, updateDraft, clearDrafts } from "./drafts";

type DraftChange = (previous: string) => string;
type PendingDraft = { saving: Promise<void>; uncommitted: DraftChange[] };
type Preference = { value: unknown; pending?: PendingDraft };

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
    if (persist && prefix) await clearDrafts(prefix).catch(warn);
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
        .catch(warn);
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
            const pending: PendingDraft = values.getState()[name]?.pending ?? {
              saving: Promise.resolve(),
              uncommitted: [],
            };
            edit.pending = pending;
            // Replay rejected changes against storage before applying the next edit.
            pending.saving = pending.saving
              .then(async () => {
                if (values.getState()[name]?.pending !== pending) return;
                pending.uncommitted.push(action as DraftChange);
                const text = await updateDraft(draftKey, (previous) =>
                  pending.uncommitted.reduce(
                    (value, change) => change(value),
                    previous,
                  ),
                );
                pending.uncommitted.length = 0;
                if (
                  values.getState()[name] === edit &&
                  currentProfile(id)?.id === profile
                )
                  values.setState({ [name]: { value: text } });
              })
              .catch(warn);
          } else void writeDraft(draftKey, next).catch(warn);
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
    ] as [T, (action: SetStateAction<T>) => void];
  }
  return { clear, useValue };
}
