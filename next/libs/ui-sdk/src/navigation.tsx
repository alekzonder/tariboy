import {
  createContext,
  useContext,
  type ComponentProps,
  type ReactNode,
} from "react";
import type { WorkspaceContext } from "./module.ts";

export type LocationOptions = {
  workspaceId?: string;
  serverId?: string;
  params?: Record<string, string>;
  target?: "new";
};

export type Navigation = {
  href(screen: string, options?: LocationOptions): string;
  open(screen: string, options?: LocationOptions): void;
};

const Context = createContext<{
  workspace: WorkspaceContext;
  navigation: Navigation;
  slot(name: string): ReactNode;
} | null>(null);
export const WorkspaceProvider = Context.Provider;

function useHost() {
  const host = useContext(Context);
  if (!host) throw new Error("Missing workspace provider");
  return host;
}

export function useWorkspaceContext() {
  return useHost().workspace;
}
export function useNavigation() {
  return useHost().navigation;
}
export function Slot({ name }: { name: string }) {
  return useHost().slot(name);
}

type LinkProps = LocationOptions & { screen: string } & Omit<
    ComponentProps<"a">,
    "href" | "target"
  >;

export function Link({
  screen,
  workspaceId,
  serverId,
  params,
  target,
  onClick,
  ...props
}: LinkProps) {
  const nav = useNavigation();
  const options = { workspaceId, serverId, params, target };
  return (
    <a
      {...props}
      href={nav.href(screen, options)}
      target={target === "new" ? "_blank" : undefined}
      onClick={(event) => {
        onClick?.(event);
        if (
          target ||
          event.defaultPrevented ||
          event.button !== 0 ||
          event.metaKey ||
          event.ctrlKey ||
          event.shiftKey ||
          event.altKey ||
          event.currentTarget.hasAttribute("download")
        )
          return;
        event.preventDefault();
        nav.open(screen, options);
      }}
    />
  );
}
