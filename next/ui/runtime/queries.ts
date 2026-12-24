import {
  QueryClient,
  useQueries,
  useQuery,
  useMutation,
} from "@tanstack/react-query";
import {
  compatible,
  ConnectionError,
  CompatibilityError,
  type RpcClient,
} from "@tariboy/client";
import type {
  ConnectionState,
  DataHost,
  SearchContext,
  Operation,
  ReadResult,
  WatchOperation,
  MutationOptions,
} from "@tariboy/ui-sdk";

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
  // A snapshot can arrive before the subscription resolves to its disposer.
  const watches = new Map<string, Promise<() => Promise<void>>>();
  cache.subscribe(({ type, query }) => {
    const hash = query.queryHash;
    const watch = query.meta?.watch as Watch | undefined;
    if (!watch) return;
    if (type === "observerAdded" && !watches.has(hash)) {
      const ready: Promise<() => Promise<void>> = Promise.resolve().then(() =>
        watches.get(hash) === ready
          ? watch.start((value) => {
              if (watches.get(hash) === ready) query.setData(value);
            })
          : async () => {},
      );
      watches.set(hash, ready);
    }
    if (
      type === "removed" ||
      (type === "observerRemoved" && !query.getObserversCount())
    ) {
      const ready = watches.get(hash);
      watches.delete(hash);
      void ready?.then((stop) => stop()).catch(() => {});
    }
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
  ): Pick<DataHost, "useRead" | "useWatches" | "useMutation"> &
    Pick<SearchContext, "cached"> {
    function target<P, R>(op: Operation<P, R>, id: string) {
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
          enabled,
        ])?.data;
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
        return enabled ? result : { data: undefined, error, isLoading: !error };
      },
      useWatches<P, R>(op: WatchOperation<P, R>, params: P, ids: string[]) {
        const packed = canonical(params);
        const targets = ids.map((id) => target(op, id));
        const queries = targets.map(({ enabled, key, rpc }) => {
          const queryKey = [...key, packed, "watch", enabled];
          const watch: Watch | undefined = enabled
            ? {
                start: async (write) => {
                  const fail = (error: Error) =>
                    write({ error, isLoading: false });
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
          return (
            enabled && data
              ? data
              : { data: undefined, error, isLoading: !error }
          ) as ReadResult<R>;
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
