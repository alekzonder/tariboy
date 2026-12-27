import type { ComponentType, ReactNode } from "react";
import type { Navigation } from "./navigation.tsx";
import type { ApiRequirement, Server, WatchOperation } from "./data.ts";

export type Dispose = () => void;

export type ResourceRef = { serverId: string; type: string; id: string };
export type WorkspaceContext = {
  workspaceId: string;
  serverId?: string;
  screen: string;
  params: Record<string, string>;
  resource?: ResourceRef;
  selection?: ResourceRef;
  apiAvailable?(requirement: ApiRequirement & { serverId?: string }): boolean;
};

export type Screen = {
  id: string;
  title?: string;
  path: string;
  scope: "workspace" | "server";
  component: ComponentType;
};

export type Widget = {
  title?: string;
  id: string;
  component: ComponentType;
  order?: number;
  when?: (context: WorkspaceContext) => boolean;
};

export type Command = {
  id: string;
  title: string;
  execute(
    context: WorkspaceContext,
    navigation: Navigation,
    notifications: ModuleContext["notifications"],
  ): void | Promise<void>;
  when?: Widget["when"];
  icon?: ComponentType<{ "aria-hidden": boolean }>;
};
export type ResourceItem = { title: string; resource: ResourceRef };
export type SearchContext = {
  signal: AbortSignal;
  workspace: WorkspaceContext;
  servers: Server[];
  cached<P, R>(
    op: WatchOperation<P, R>,
    params: P,
    serverId: string,
  ): R | undefined;
};
export type SearchSource = {
  id: string;
  title: string;
  search(
    query: string,
    context: SearchContext,
  ): readonly ResourceItem[] | Promise<readonly ResourceItem[]>;
};
export type AttentionItem = ResourceItem & { id: string };
export type AttentionSource = {
  id: string;
  source: () => readonly AttentionItem[];
};
export type Notification = {
  type: "success" | "info" | "error";
  message: string;
  detail?: string;
  display?: "toast" | "recent";
  icon?: ComponentType<{ "aria-hidden": boolean }>;
  action?(dismiss: Dispose): ReactNode;
};

export type ModuleContext = {
  commands: { register(command: Command): Dispose };
  search: { register(source: SearchSource): Dispose };
  attention: { register(source: AttentionSource): Dispose };
  notifications: { toast(value: Notification): void };
  screens: { register(screen: Screen): Dispose };
  slots: { register(slot: string, widget: Widget): Dispose };
};

export type UiModule = {
  id: string;
  activate(ctx: ModuleContext): Dispose | void;
};

export function defineModule(m: UiModule): UiModule {
  return m;
}
