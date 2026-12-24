import type { RpcClient, StreamCursor } from "@tariboy/client";
import type { StreamSource, StreamState } from "@tariboy/ui-sdk";

export function streamWatch<P, E>(
  source: StreamSource<P, E>,
  params: P,
  rpc: RpcClient,
  cursor: StreamCursor = {},
) {
  return {
    async start(write: (value: StreamState<E>) => void) {
      let state: StreamState<E> = { status: "connecting", cursor };
      try {
        return await source.bind(rpc).stream(
          params,
          cursor,
          (data) => {
            state = {
              status: "active",
              data,
              cursor: { generation: data.generation, after: data.seq },
            };
            write(state);
          },
          (end) => write({ ...state, status: end.reason, error: end.error }),
        );
      } catch (error) {
        write({ ...state, status: "error", error: error as Error });
        return async () => {};
      }
    },
  };
}
