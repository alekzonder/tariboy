import {
  createContext,
  useContext,
  type ComponentProps,
  type Dispatch,
  type SetStateAction,
} from "react";
import type {
  CoreThreadConfigureParams,
  CoreAgentGetResult,
} from "@tariboy/core-client";
import { Slot } from "./navigation.tsx";

type Change = CoreThreadConfigureParams["environment"];
export type FirstResources = {
  expected: NonNullable<Change["expected"]>;
  draft: string;
};
export type ComposerControls = {
  completion?: Pick<
    ComponentProps<"textarea">,
    | "aria-activedescendant"
    | "aria-autocomplete"
    | "aria-controls"
    | "onSelect"
    | "onBlur"
    | "onChange"
    | "onKeyDown"
    | "onCompositionStart"
    | "onCompositionEnd"
  >;
  change(text: string): void;
  prepare(action: (env?: Change) => void): void;
  firstResources(): FirstResources | undefined;
  clear(): void;
  blocked: boolean;
  hasSelection: boolean;
};
export type ComposerProps = {
  serverId: string;
  threadId?: string;
  cwd: string;
  harness: string;
  draft: string;
  setDraft: (text: string) => void;
  draftKey: string;
  activity?: string;
  agent?: CoreAgentGetResult;
  live?: boolean;
  exportId?: string;
  exportDigest?: string;
  disabled?: boolean;
};
type Contexts = {
  "sidebar.links": { cwd?: string };
  "thread.fields": {
    serverId: string;
    recent: string[];
    error?: Error;
    pending: boolean;
  };
  "agent.settings": { serverId: string; imageRef: string; close: () => void };
  "agent.settings.sections": { serverId: string; agent: string };
  "image.agents": { serverId: string; digest: string };
  "composer.suggestions": ComposerProps & {
    selection: [string, Dispatch<SetStateAction<string>>, boolean?];
    connect(controls: ComposerControls): () => void;
  };
};
const Context = createContext<{ name: string; value: unknown } | null>(null);
export function ContextSlot<K extends keyof Contexts>({
  name,
  value,
}: {
  name: K;
  value: Contexts[K];
}) {
  return (
    <Context.Provider value={{ name, value }}>
      <Slot name={name} />
    </Context.Provider>
  );
}
export function useSlotContext<K extends keyof Contexts>(name: K): Contexts[K] {
  const slot = useContext(Context);
  if (slot?.name !== name) throw Error("Expected slot " + name);
  return slot.value as Contexts[K];
}
