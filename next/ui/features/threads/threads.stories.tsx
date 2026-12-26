import { useState, type ComponentType } from "react";
import { QueryClient, useQuery, useMutation } from "@tanstack/react-query";
import {
  DataProvider,
  WorkspaceProvider,
  type DataHost,
  type Navigation,
  type WorkspaceContext,
  type Operation,
  type MutationOptions,
} from "@tariboy/ui-sdk";
import type {
  CoreThreadCreateParams,
  CoreHarnessInspectParams,
  CoreThreadListResult,
} from "@tariboy/core-client";
import type { RpcClient } from "@tariboy/client";
import { threads } from "./index";

export default { title: "Threads/Session", excludeStories: ["Scenario"] };
export const Settings = () => <Scenario action="settings" />;
export const Rename = () => <Scenario action="rename" />;
export const Delete = () => <Scenario action="delete" />;
export const Unload = () => <Scenario action="unload" />;
export const Empty = () => <Scenario list empty />;
export const TwoServers = () => <Scenario list />;
export const Partial = () => <Scenario list offline />;
export const Create = () => <Scenario />;

const servers = ["A", "B"].map((id) => ({
  id,
  name: "Studio " + id,
  url: "https://studio-" + id + ".example",
  mode: "secure" as const,
}));
const screens: Record<string, ComponentType> = {};
threads.activate({
  commands: { register: () => () => {} },
  search: { register: () => () => {} },
  attention: { register: () => () => {} },
  notifications: { toast: () => {} },
  screens: {
    register(screen) {
      screens["core." + screen.id] = screen.component;
      return () => {};
    },
  },
  slots: { register: () => () => {} },
});

type CreateCall = (params: CoreThreadCreateParams) => Promise<{ id: string }>;
export function Scenario({
  action,
  members,
  harnesses,
  list,
  empty,
  offline,
  inspect,
  createA,
  createB,
  send,
  open,
}: {
  action?: string;
  members?: string[];
  harnesses?: string[];
  list?: boolean;
  empty?: boolean;
  offline?: boolean;
  inspect?: (
    serverId: string,
    params: CoreHarnessInspectParams,
  ) => string[] | Promise<string[]> | undefined;
  createA?: CreateCall;
  createB?: CreateCall;
  send?: () => void;
  open?: Navigation["open"];
}) {
  const [client] = useState(
    () => new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  );
  const [workspace, go] = useState<WorkspaceContext>({
    workspaceId: "default",
    screen: action
      ? "core.threadAction"
      : list
        ? "core.threads"
        : "core.newThread",
    serverId: action ? "A" : undefined,
    params: action ? { id: "42", action } : {},
  });
  const Screen = screens[workspace.screen];
  const host: DataHost = {
    servers: (req) =>
      servers.filter(
        ({ id }) =>
          (!members || members.includes(id)) && !(req && offline && id === "B"),
      ),
    connection: () => ({ status: "connected", apis: {} }),
    rpc(id) {
      const Harness = id === "A" ? "codex" : "opencode";
      const caps = {
        Harness,
        Installed: true,
        Mode: "session",
        Modes: ["session"],
      };
      return {
        async call(
          method: string,
          params: CoreThreadCreateParams & CoreHarnessInspectParams,
        ) {
          if (method === "core.harness.list")
            return (harnesses ?? [Harness]).map((Harness) => ({
              ...caps,
              Harness,
            }));
          if (method === "core.harness.inspect") {
            const choices =
              (await inspect?.(id, params)) ??
              (id === "A" ? ["ask", "default", "read-only"] : ["default"]);
            return {
              ...caps,
              Harness: params.name,
              Fields: {
                model: { Values: ["standard"] },
                effort: { Values: ["high"] },
                permission_mode: { Values: choices },
              },
            };
          }
          if (method === "core.thread.create") {
            const create = id === "A" ? createA : createB;
            if (!create) throw new Error("This preview has no server.");
            return create(params);
          }
          if (method === "core.thread.send") send?.();
          throw new Error(method);
        },
      } as unknown as RpcClient;
    },
    useStream: () => ({ status: "connecting" }),
    useRead(op, params, { serverId }) {
      return useQuery(
        {
          queryKey: [serverId, op.method, params, harnesses],
          queryFn: () => op.bind(host.rpc(serverId))(params),
        },
        client,
      );
    },
    useMutation<P, R>(op: Operation<P, R>, { serverId }: MutationOptions) {
      const mutation = useMutation(
        { mutationFn: (params: P) => op.bind(host.rpc(serverId))(params) },
        client,
      );
      return {
        ...mutation,
        mutate: mutation.mutateAsync,
        pending: mutation.variables,
        optimistic: undefined,
      };
    },
    useWatches<P, R>(_op: unknown, _params: P, ids: string[]) {
      return ids.map((id) => {
        const rows: CoreThreadListResult = empty
          ? []
          : [
              {
                id: "42",
                title: "Audit the launch checklist for the December release",
                cwd: "/projects/studio/desktop/experiments/accessibility/regression-checks",
                status: action === "unload" ? "ready" : "new",
                run_id: action === "unload" ? "run" : undefined,
                permission_mode: "ask",
                harness: "codex",
                history: "",
                resume: "",
                created_at: "",
                updated_at: "",
              },
            ];
        const error = offline && id === "B" ? new Error("Offline") : null;
        return {
          data: error ? undefined : ((action ? rows[0] : rows) as R),
          error,
          isLoading: false,
        };
      });
    },
    usePreference: (_owner, _key, initial) => useState(initial),
  };
  return (
    <WorkspaceProvider
      value={{
        workspace,
        navigation: {
          href: (screen) => "#" + screen,
          open:
            open ??
            ((screen, options) =>
              go({
                workspaceId: "default",
                screen,
                serverId: options?.serverId,
                params: options?.params ?? {},
              })),
        },
        slot: () => null,
      }}
    >
      <DataProvider value={host}>
        <Screen />
      </DataProvider>
    </WorkspaceProvider>
  );
}
