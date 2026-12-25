import {
  QueryClient,
  useQueries,
  useQuery,
  useMutation,
} from "@tanstack/react-query";
import {
  compatible,
  ConnectionError,
  HttpError,
  CompatibilityError,
  type RpcClient,
} from "@tariboy/client";
import { streamWatch } from "./streams";
import type {
  StreamState,
  StreamSource,
  ConnectionState,
  DataHost,
  SearchContext,
  Operation,
  ReadResult,
  WatchOperation,
  MutationOptions,
} from "@tariboy/ui-sdk";

function transient(error: unknown) {
  return (
    error instanceof ConnectionError ||
    (error instanceof HttpError &&
      (error.status >= 500 || [408, 429].includes(error.status)))
  );
}

type Watch = {
  start: (write: (value: unknown) => void) => Promise<() => Promise<void>>;
};

// Match the transport's JSON values, including exact integer literals.
function canonical(params: unknown) {
  return JSON.stringify(params, (_, value) => {
    if (typeof value === "bigint")
      return (JSON as JSON & { rawJSON(value: string): unknown }).rawJSON(
        value.toString(),
      );
    if (value && typeof value === "object" && !Array.isArray(value))
      return Object.fromEntries(
        Object.keys(value)
          .sort()
          .map((k) => [k, value[k]]),
      );
    return value;
  });
}

export function createQueries() {
  const client = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        networkMode: "always",
        gcTime: 0,
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
        refetchOnMount: false,
      },
      mutations: { retry: false, networkMode: "always", gcTime: 0 },
    },
  });
  const cache = client.getQueryCache();
  const running = new WeakSet();
  cache.subscribe(({ type, query }) => {
    if (
      (type !== "observerAdded" && type !== "observerOptionsUpdated") ||
      !query.getObserversCount() ||
      running.has(query)
    )
      return;
    const watch = query.meta?.watch as Watch | undefined;
    if (!watch) return;
    running.add(query);
    let active = true;
    const ready = Promise.resolve().then(() =>
      active
        ? watch.start((value) => {
            if (active) query.setData(value);
          })
        : async () => {},
    );
    const detach = cache.subscribe((event) => {
      if (event.query !== query) return;
      if (
        event.type === "removed" ||
        (event.type === "observerOptionsUpdated" && !query.meta?.watch) ||
        (event.type === "observerRemoved" && !query.getObserversCount())
      ) {
        active = false;
        running.delete(query);
        detach();
        // Keep the last snapshot marked stale until the new subscription publishes.
        if (
          event.type === "observerOptionsUpdated" &&
          query.queryKey.at(-1) === "watch" &&
          query.state.data
        )
          query.setData({ ...query.state.data, stale: true });
        void ready.then((stop) => stop()).catch(() => {});
      }
    });
  });
  function clear(serverId: string) {
    client.removeQueries({ queryKey: [serverId] });
    const mutations = client.getMutationCache();
    for (const entry of mutations.findAll({ mutationKey: [serverId] }))
      mutations.remove(entry);
  }
  function hooks(
    connection: (id: string) => ConnectionState,
    rpc: (id: string) => RpcClient,
  ): Pick<DataHost, "useRead" | "useStream" | "useWatches" | "useMutation"> &
    Pick<SearchContext, "cached"> {
    function target(
      op: Pick<Operation<unknown, unknown>, "method" | "version">,
      id: string,
    ) {
      const owner = op.method.split(".")[0];
      const api = owner === "daemon" ? "core" : owner;
      const state = connection(id);
      const error =
        state.status === "connected"
          ? compatible(state.apis[api], op.version)
            ? null
            : new CompatibilityError("API unavailable or incompatible")
          : state.status === "connecting"
            ? null
            : (state.error ?? new ConnectionError("Server unavailable"));
      const enabled = state.status === "connected" && !error;
      return {
        enabled,
        error,
        key: [id, state.profileId, api, op.version, op.method],
        rpc: rpc(id),
      };
    }
    return {
      cached<P, R>(op: WatchOperation<P, R>, params: P, id: string) {
        const { enabled, key } = target(op, id);
        if (!enabled) return;
        return client.getQueryData<ReadResult<R>>([
          ...key,
          canonical(params),
          "watch",
        ])?.data;
      },
      useStream<P, E>(
        source: StreamSource<P, E>,
        params: P,
        { serverId }: { serverId: string },
      ): StreamState<E> {
        const { enabled, key, rpc, error } = target(source, serverId);
        // Keep the applied cursor in the observed query while the transport is offline.
        const queryKey = [...key, canonical(params), "stream"];
        const watch = enabled
          ? streamWatch(
              source,
              params,
              rpc,
              client.getQueryData<StreamState<E>>(queryKey)?.cursor,
            )
          : undefined;
        const { data } = useQuery<StreamState<E>>(
          {
            queryKey,
            enabled: false,
            meta: { watch },
          },
          client,
        );
        if (error) return { status: "error", error, cursor: data?.cursor };
        return enabled && data
          ? data
          : { status: "connecting", cursor: data?.cursor };
      },
      useRead(op, params, { serverId }) {
        const { enabled, key, error, rpc } = target(op, serverId);
        const result = useQuery(
          {
            enabled,
            queryKey: [...key, canonical(params), "read"],
            queryFn: ({ signal }) => op.bind(rpc)(params, { signal }),
          },
          client,
        );
        const data =
          error instanceof CompatibilityError ||
          (result.isError && !transient(result.error))
            ? undefined
            : result.data;
        return {
          data,
          error: enabled ? result.error : error,
          stale:
            data !== undefined &&
            (!enabled || result.isFetching || result.isError),
          isLoading: enabled ? result.isLoading : !error && data === undefined,
        };
      },
      useWatches<P, R>(op: WatchOperation<P, R>, params: P, ids: string[]) {
        const packed = canonical(params);
        const targets = ids.map((id) => target(op, id));
        const queries = targets.map(({ enabled, key, rpc }) => {
          const queryKey = [...key, packed, "watch"];
          const watch: Watch | undefined = enabled
            ? {
                start: async (write) => {
                  const fail = (error: Error) => {
                    const data = transient(error)
                      ? client.getQueryData<ReadResult<R>>(queryKey)?.data
                      : undefined;
                    write({
                      data,
                      stale: data !== undefined,
                      error,
                      isLoading: false,
                    });
                  };
                  try {
                    return await op
                      .bind(rpc)
                      .watch(
                        params,
                        (data) =>
                          write({ data, error: null, isLoading: false }),
                        fail,
                      );
                  } catch (e) {
                    fail(e as Error);
                    return async () => {};
                  }
                },
              }
            : undefined;
          return { queryKey, enabled: false, meta: { watch } };
        });
        const rows = useQueries({ queries }, client);
        return rows.map(({ data }, i) => {
          const { enabled, error } = targets[i];
          const snapshot = data as ReadResult<R> | undefined;
          if (enabled && snapshot) return snapshot;
          const value =
            error instanceof CompatibilityError ? undefined : snapshot?.data;
          return {
            data: value,
            error,
            stale: value !== undefined,
            isLoading: !error && value === undefined,
          };
        });
      },
      useMutation<P, R>(
        op: Operation<P, R>,
        { serverId, strategy = "confirmed" }: MutationOptions,
      ) {
        const { enabled, key, error, rpc } = target(op, serverId);
        const targetKey = JSON.stringify(key);
        const result = useMutation(
          {
            mutationKey: key,
            mutationFn: async ({
              params,
              target,
            }: {
              params: P;
              target: string;
            }) => {
              if (target !== targetKey)
                throw new ConnectionError("Server changed");
              if (!enabled) throw error ?? new ConnectionError("Connecting");
              return op.bind(rpc)(params);
            },
          },
          client,
        );
        // The observer resets after render when its mutation key changes.
        const current = result.variables?.target === targetKey;
        const isPending = current && result.isPending;
        const input = isPending ? result.variables?.params : undefined;
        return {
          mutate: (params: P) =>
            result.mutateAsync({ params, target: targetKey }),
          isPending,
          error: current ? result.error : null,
          data: current ? result.data : undefined,
          pending: strategy === "pending" ? input : undefined,
          optimistic: strategy === "optimistic" ? input : undefined,
        };
      },
    };
  }
  return { hooks, clear };
}
