import type { ComponentType } from "react";

export type Dispose = () => void;

export type ResourceRef = { serverId: string; type: string; id: string };
export type WorkspaceContext = {
  workspaceId: string;
  serverId?: string;
  screen: string;
  params: Record<string, string>;
  resource?: ResourceRef;
  selection?: ResourceRef;
};

export type Screen = {
  id: string;
  title?: string;
  path: string;
  scope: "workspace" | "server";
  component: ComponentType;
};

export type Widget = {
  id: string;
  component: ComponentType;
  order?: number;
  when?: (context: WorkspaceContext) => boolean;
};

export type ModuleContext = {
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
