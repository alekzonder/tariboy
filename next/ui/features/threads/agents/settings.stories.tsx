import { useState, type ReactNode } from "react";
import { QueryClient, useQuery } from "@tanstack/react-query";
import type {
  CoreAgentGetResult,
  CoreHarnessInspectParams,
  CoreImageInspectParams,
} from "@tariboy/core-client";
import {
  DataProvider,
  WorkspaceProvider,
  type DataHost,
  type Navigation,
} from "@tariboy/ui-sdk";
import { Button } from "@tariboy/design-system";
import { AgentSettings } from "./settings";

export default {
  title: "Agents/Settings",
  excludeStories: ["Preview", "existing"],
};
export const existing = {
  name: "developer",
  running: false,
  image: "team:stable",
  digest: "111",
  harness: "codex",
  execution_mode: "session",
  session_policy: "persistent",
  permission_mode: "ask",
  session_id: "abc",
  cwd: "/project",
  capabilities: ["mail"],
  model: "A",
  timeout_seconds: 600,
  interval_seconds: 300,
};
export const NewAgent = () => <Preview />;
export const ModelAndEffort = () => <Preview initial={existing} />;

const images = [
  {
    name: "team",
    digest: "111",
    tags: ["stable"],
    capabilities: ["mail", "tasks"],
    mcp: [{ name: "tools", command: "./tool-server" }],
  },
  {
    name: "review",
    digest: "222",
    tags: ["dev"],
    capabilities: ["mail", "tasks"],
    mcp: [{ name: "tools", command: "./new-server" }],
  },
];
export function Preview({
  initial,
  create,
  update,
  inspect,
  open,
  slot = () => null,
}: {
  initial?: CoreAgentGetResult;
  create?: (args: unknown) => void;
  update?: (args: unknown) => void;
  inspect?: (params: CoreHarnessInspectParams) => Promise<string[]>;
  open?: Navigation["open"];
  slot?: (name: string) => ReactNode;
}) {
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  );
  const [visible, show] = useState(true);
  const host = {
    servers: () => ["A", "B"].map((id) => ({ id, name: "Studio " + id })),
    connection: () => ({ status: "connected", profileId: "example", apis: {} }),
    useRead: (
      { method }: { method: string },
      params: CoreHarnessInspectParams & CoreImageInspectParams,
      { serverId }: { serverId: string },
    ) =>
      useQuery(
        {
          queryKey: [serverId, method, params],
          enabled: !!serverId,
          async queryFn() {
            if (method === "core.image.list") return images;
            if (method === "core.image.inspect") {
              const image = images.find(
                (image) => "sha256:" + image.digest === params.ref,
              );
              if (!image) throw Error("Image unavailable");
              return image;
            }
            if (method === "core.harness.list")
              return ["codex", "opencode"].map((Harness) => ({
                Harness,
                Installed: true,
                Modes: ["session", "tmux", "exec"],
              }));
            if (method === "core.harness.inspect")
              return {
                Harness: params.name,
                Mode: params.mode,
                Installed: true,
                Fields: {
                  model: { Values: ["A", "B"] },
                  effort: {
                    Support: "supported",
                    Values: (await inspect?.(params)) ?? ["low", "high"],
                  },
                  permission_mode: { Values: ["ask", "read-only"] },
                },
              };
            throw Error(method);
          },
        },
        client,
      ),
    useMutation: ({ method }: { method: string }) => ({
      async mutate(args: unknown) {
        if (method === "core.agent.create") create?.(args);
        else if (method === "core.agent.update") update?.(args);
        else throw Error(method);
        return { name: "returned" };
      },
      isPending: false,
      error: null,
    }),
  } as unknown as DataHost;
  return (
    <WorkspaceProvider
      value={{
        workspace: { workspaceId: "demo", screen: "core.agents", params: {} },
        navigation: { href: () => "#", open: open ?? (() => {}) },
        slot,
      }}
    >
      <DataProvider value={host}>
        <Button onClick={() => show(true)}>Open settings</Button>
        {visible && (
          <AgentSettings
            serverId="A"
            initial={initial}
            close={() => show(false)}
          />
        )}
      </DataProvider>
    </WorkspaceProvider>
  );
}
