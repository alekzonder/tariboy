import type {
  RpcClient,
  StreamBatch,
  StreamCursor,
  StreamEnd,
} from "@tariboy/client";

export type StreamSource<P, E> = {
  method: string;
  version: string;
  bind: (client: RpcClient) => {
    stream(
      params: P,
      cursor: StreamCursor,
      onBatch: (batch: StreamBatch<E>) => void,
      onEnd: (end: StreamEnd) => void,
    ): Promise<() => Promise<void>>;
  };
};
export type StreamState<E> = {
  status: "connecting" | "active" | "complete" | "error" | "unsubscribe";
  data?: StreamBatch<E>;
  cursor?: StreamCursor;
  error?: Error;
};
