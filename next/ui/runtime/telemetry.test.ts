import { expect, test, vi, afterEach } from "vitest";
import { createTelemetry } from "./telemetry";

afterEach(() => {
  vi.useRealTimers();
});

test("concurrent browser actions parent their own RPCs without application data", async () => {
  vi.useFakeTimers();
  const batches: unknown[][] = [];
  const t = await createTelemetry(
    { tracing: true, logs: true, log_level: "DEBUG" },
    async (batch) => {
      batches.push(batch);
    },
  );
  const send = t.begin("core.thread.send"),
    stop = t.begin("core.agent.stop");
  const parent = send.traceparent;
  expect(parent).toMatch(/^00-[a-f0-9]{32}-[a-f0-9]{16}-01$/);
  expect(stop.traceparent).not.toBe(parent);
  stop.end(new Error("private marker"));
  send.end();
  t.begin("dynamic.private").end();
  await vi.advanceTimersByTimeAsync(500);
  const rows = batches.flat() as Record<string, unknown>[];
  expect(JSON.stringify(rows)).not.toContain("private");
  const names = new Map(
    rows.filter((r) => r.kind === "span").map((r) => [r.name, r]),
  );
  const action = names.get("web.thread.send")!;
  const call = rows.find(
    (r) => r.kind === "span" && r.span_id === parent?.split("-")[2],
  );
  expect(call).toMatchObject({
    name: "web.rpc.call",
    parent_span_id: action.span_id,
    trace_id: action.trace_id,
    status: "UNSET",
  });
  expect(
    rows.find(
      (r) => r.code === "operation.started" && r.span_id === call?.span_id,
    ),
  ).toMatchObject({ message: "web.rpc.call", level: "DEBUG" });
  expect(names.get("web.agent.stop")).toMatchObject({
    status: "ERROR",
    attrs: { outcome: "error" },
  });
  t.close();
});

test("logs-only mode respects thresholds and drops pending data at close", async () => {
  vi.useFakeTimers();
  const submit = vi.fn(async () => {});
  const t = await createTelemetry(
    { tracing: false, logs: true, log_level: "WARN" },
    submit,
  );
  const s = t.begin("daemon.stream");
  expect(s.traceparent).toBeUndefined();
  s.end(new DOMException("hidden", "TimeoutError"));
  t.begin("daemon.watch").end();
  await vi.advanceTimersByTimeAsync(500);
  expect(submit).toHaveBeenCalledWith([
    expect.objectContaining({
      message: "web.stream.subscribe",
      level: "ERROR",
      attrs: { outcome: "timeout" },
    }),
  ]);
  expect(JSON.stringify(submit.mock.calls)).not.toMatch(
    /hidden|trace_id|span_id/,
  );
  t.begin("core.thread.send").end(new Error());
  t.close();
  await vi.advanceTimersByTimeAsync(500);
  expect(submit).toHaveBeenCalledTimes(1);
});

test("bounded uploads stay separate and never retry a failed batch", async () => {
  vi.useFakeTimers();
  const submit = vi.fn(async (batch: unknown[]) => {
    expect(batch.length).toBeLessThanOrEqual(64);
    throw new Error();
  });
  const t = await createTelemetry(
    { tracing: true, logs: true, log_level: "DEBUG" },
    submit,
  );
  for (let i = 0; i < 200; i++) t.begin("core.thread.watch").end();
  await vi.advanceTimersByTimeAsync(1000);
  expect(submit).toHaveBeenCalledTimes(1);
  expect(submit.mock.calls[0][0]).toHaveLength(64);
  t.close();
});
