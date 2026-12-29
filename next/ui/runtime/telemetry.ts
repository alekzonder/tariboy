import {
  ROOT_CONTEXT,
  SpanKind,
  SpanStatusCode,
  trace,
  type Span,
} from "@opentelemetry/api";
import {
  NoopSpanProcessor,
  TracerProvider,
  type ReadableSpan,
} from "@opentelemetry/sdk-trace";
import type { TelemetryFactory } from "@tariboy/client";

const actions = new Map([
  ["core.thread.create", "web.thread.create"],
  ["core.thread.send", "web.thread.send"],
  ["core.thread.cancel", "web.thread.cancel"],
  ["core.agent.start", "web.agent.start"],
  ["core.agent.stop", "web.agent.stop"],
  ["core.iteration.start", "web.iteration.start"],
]);
const subscriptions = new Set([
  "daemon.stream",
  "daemon.watch",
  "core.thread.watch",
]);

function result(error: unknown) {
  if (error === undefined) return "success";
  if (error instanceof Error || error instanceof DOMException) {
    if (error.name === "AbortError") return "canceled";
    if (error.name === "TimeoutError") return "timeout";
  }
  return "error";
}

function fields(name: string, span?: Span | ReadableSpan) {
  const ids = span?.spanContext();
  return {
    v: 1,
    service: "web",
    component: name.slice(0, name.lastIndexOf(".")),
    trace_id: ids?.traceId,
    span_id: ids?.spanId,
  };
}

export const createTelemetry: TelemetryFactory = async (policy, submit) => {
  let closed = false,
    uploading = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const queue: unknown[] = [];
  function schedule() {
    if (!closed && !uploading && !timer && queue.length)
      timer = setTimeout(flush, 150);
  }
  async function flush() {
    timer = undefined;
    uploading = true;
    try {
      await submit(queue.splice(0));
    } catch {
      /* No retry across profile changes. */
    } finally {
      uploading = false;
      schedule();
    }
  }
  function enqueue(row: unknown) {
    if (closed || queue.length >= 64) return;
    queue.push(row);
    schedule();
  }
  class Processor extends NoopSpanProcessor {
    onEnd(s: ReadableSpan) {
      enqueue({
        ...fields(s.name, s),
        kind: "span",
        name: s.name,
        time: new Date(
          s.startTime[0] * 1000 + s.startTime[1] / 1e6,
        ).toISOString(),
        duration_ms: s.duration[0] * 1000 + s.duration[1] / 1e6,
        parent_span_id: s.parentSpanContext?.spanId,
        span_kind: s.kind === SpanKind.CLIENT ? "client" : "internal",
        status: s.status.code === SpanStatusCode.ERROR ? "ERROR" : "UNSET",
        attrs: { outcome: s.attributes.outcome },
      });
    }
  }
  const provider = policy.tracing
    ? new TracerProvider({ spanProcessors: [new Processor()] })
    : undefined;
  const tracer = provider?.getTracer("web");
  function start(name: string, kind: SpanKind, parent?: Span) {
    const span = tracer?.startSpan(
      name,
      { kind },
      parent ? trace.setSpan(ROOT_CONTEXT, parent) : ROOT_CONTEXT,
    );
    function log(outcome?: string) {
      const failure = outcome === "error" || outcome === "timeout";
      if (!policy.logs || (!failure && policy.log_level !== "DEBUG")) return;
      enqueue({
        ...fields(name, span),
        kind: "log",
        time: new Date().toISOString(),
        level: failure ? "ERROR" : "DEBUG",
        code: outcome ? "operation.finished" : "operation.started",
        message: name,
        attrs: outcome ? { outcome } : undefined,
      });
    }
    log();
    return {
      span,
      end(outcome: string) {
        if (outcome === "error" || outcome === "timeout")
          span?.setStatus({ code: SpanStatusCode.ERROR });
        span?.setAttribute("outcome", outcome);
        span?.end();
        log(outcome);
      },
    };
  }
  return {
    begin(method) {
      const name = actions.get(method);
      const action = name ? start(name, SpanKind.INTERNAL) : undefined;
      const rpcName = subscriptions.has(method)
        ? "web.stream.subscribe"
        : "web.rpc.call";
      let call = action ? undefined : start(rpcName, SpanKind.CLIENT);
      return {
        get traceparent() {
          if (closed) return;
          call ??= start(rpcName, SpanKind.CLIENT, action?.span);
          const sc = call.span?.spanContext();
          return sc ? `00-${sc.traceId}-${sc.spanId}-01` : undefined;
        },
        end(error) {
          const outcome = result(error);
          call?.end(outcome);
          action?.end(outcome);
        },
      };
    },
    close() {
      closed = true;
      clearTimeout(timer);
      queue.length = 0;
      void provider?.shutdown().catch(() => {});
    },
  };
};
