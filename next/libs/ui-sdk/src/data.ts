import {
  useLayoutEffect,
  useRef,
  createContext,
  useContext,
  type Dispatch,
  type SetStateAction,
} from "react";
import type { StreamSource, StreamState } from "./stream.ts";
import type { RpcClient, CallOptions } from "@tariboy/client";

import type {
  UploadThreadAttachmentsResult,
  ThreadAttachmentsInfoResult,
} from "@tariboy/http-client";
export type { UploadThreadAttachmentsResult, ThreadAttachmentsInfoResult };

export type ThreadAttachments = {
  upload(
    threadId: string,
    cwd: string,
    files: File[],
    signal: AbortSignal,
  ): Promise<UploadThreadAttachmentsResult>;
  info(threadId: string, ids: string[]): Promise<ThreadAttachmentsInfoResult>;
};

export type Server = {
  id: string;
  name: string;
  url: string;
  mode: "local" | "secure";
};
export type ConnectionState = {
  status: "connecting" | "connected" | "offline" | "signed-out";
  profileId?: string;
  apis: Readonly<Record<string, string>>;
  error?: Error;
};
export type ApiRequirement = { api: string; version: string };
type Target = { serverId: string };
type Method<P, R> = (params: P, options?: CallOptions) => Promise<R>;
export type Operation<P, R> = {
  method: string;
  version: string;
  bind: (client: RpcClient) => Method<P, R>;
};
export type WatchOperation<P, R> = Omit<Operation<P, R>, "bind"> & {
  bind: (client: RpcClient) => Method<P, R> & {
    watch(
      params: P,
      next: (value: R) => void,
      error: (error: Error) => void,
    ): Promise<() => Promise<void>>;
  };
};
export type ReadResult<R> = {
  stale?: boolean;
  data: R | undefined;
  isLoading: boolean;
  error: Error | null;
};
export type MutationOptions = Target & {
  strategy?: "pending" | "confirmed" | "optimistic";
};
export type PreferenceOptions =
  | { scope: "device" | "workspace" }
  | ({ scope: "server"; draft?: true } & Target);

export interface DataHost {
  servers(requirement?: ApiRequirement): Server[];
  connection(id: string): ConnectionState;
  rpc(id: string): RpcClient;
  threadAttachments?(id: string): ThreadAttachments | undefined;
  useStream<P, E>(
    source: StreamSource<P, E>,
    params: P,
    target: Target,
  ): StreamState<E>;
  useRead<P, R>(op: Operation<P, R>, params: P, target: Target): ReadResult<R>;
  useWatches<P, R>(
    op: WatchOperation<P, R>,
    params: P,
    ids: string[],
  ): ReadResult<R>[];
  useMutation<P, R>(
    op: Operation<P, R>,
    options: MutationOptions,
  ): {
    mutate: (params: P) => Promise<R>;
    isPending: boolean;
    error: Error | null;
    data: R | undefined;
    pending: P | undefined;
    optimistic: P | undefined;
  };
  usePreference<T>(
    owner: string,
    key: string,
    initial: T,
    options: PreferenceOptions,
  ): [T, Dispatch<SetStateAction<T>>, boolean?];
}
const Context = createContext<DataHost | null>(null);
const Owner = createContext("core");
export const DataProvider = Context.Provider;
export const ModuleProvider = Owner.Provider;
function useHost() {
  const host = useContext(Context);
  if (!host) throw new Error("Missing data provider");
  return host;
}

export function useServers(requirement?: ApiRequirement) {
  return useHost().servers(requirement);
}
export function useApiAvailable({
  serverId,
  api,
  version,
}: Target & ApiRequirement) {
  return useServers({ api, version }).some((s) => s.id === serverId);
}
export function useConnection(serverId: string) {
  return useHost().connection(serverId);
}
export function useThreadAttachments(serverId: string) {
  return useHost().threadAttachments?.(serverId);
}
export function useRpcClient(serverId: string) {
  return useHost().rpc(serverId);
}
export function useQuery<P, R>(
  op: Operation<P, R>,
  params: NoInfer<P>,
  target: Target,
) {
  return useHost().useRead(op, params, target);
}
export function useWatch<P, R>(
  op: WatchOperation<P, R>,
  params: NoInfer<P>,
  { serverId }: Target,
) {
  return useHost().useWatches(op, params, [serverId])[0]!;
}
export function useWorkspaceWatch<P, R>(
  op: WatchOperation<P, R>,
  params: NoInfer<P>,
) {
  const ids = useServers().map((s) => s.id);
  const rows = useHost().useWatches(op, params, ids);
  const data = rows.flatMap(({ data }, i) =>
    data === undefined ? [] : [{ serverId: ids[i]!, value: data }],
  );
  const errors = rows.flatMap(({ error }, i) =>
    error ? [{ serverId: ids[i]!, error }] : [],
  );
  const staleServerIds = ids.filter((_, i) => rows[i].stale);
  const isLoading = rows.some((r) => r.isLoading);
  return {
    data,
    errors,
    staleServerIds,
    isLoading,
    isPartial:
      data.length > 0 &&
      (errors.length > 0 || staleServerIds.length > 0 || isLoading),
  };
}
export function useMutation<P, R>(
  op: Operation<P, R>,
  options: MutationOptions,
) {
  return useHost().useMutation(op, options);
}
export function usePreference<T>(
  key: string,
  initial: T,
  options: PreferenceOptions,
) {
  return useHost().usePreference(useContext(Owner), key, initial, options);
}
export function serverName(servers: Server[], id: string) {
  const match = servers.find((s) => s.id === id);
  if (!match) return id;
  return servers.some((s) => s.name === match.name && s.id !== id)
    ? match.name + " (" + match.url + ")"
    : match.name;
}

// RPC failures and operation diagnostics carry arbitrary JSON. Expose only public fields.
export function diagnosticFields(data: unknown) {
  const fields: Record<string, string> = {};
  if (!data || typeof data !== "object") return fields;
  const detail = "error" in data ? data.error : data;
  if (detail && typeof detail === "object") {
    if ("message" in detail && typeof detail.message === "string")
      fields.Message = detail.message;
    if ("code" in detail && typeof detail.code === "string")
      fields.Code = detail.code;
    if ("hint" in detail && typeof detail.hint === "string")
      fields.Hint = detail.hint;
  }
  if (
    "request_id" in data &&
    typeof data.request_id === "string" &&
    data.request_id
  )
    fields["Request ID"] = data.request_id;
  return fields;
}

export function useStream<P, E>(
  source: StreamSource<P, E>,
  params: NoInfer<P>,
  target: Target,
): StreamState<E> {
  return useHost().useStream(source, params, target);
}

// Display only. Callers must validate against the current response.
export function useWhileLoading<T>(key: string, value: T, loading: boolean) {
  const last = useRef<{ key: string; value: T }>(undefined);
  useLayoutEffect(() => {
    if (!loading) last.current = { key, value };
    else if (last.current?.key !== key) last.current = undefined;
  });
  return loading && last.current?.key === key ? last.current.value : value;
}
