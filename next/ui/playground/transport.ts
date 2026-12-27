import { matchesThread } from "../features/threads/api";
import { ConnectionError, RpcError, type RpcClient } from "@tariboy/client";
import type {
  CoreHarnessInspectResult,
  CoreThreadPageParams,
  CoreThreadCancelParams,
  CoreThreadCreateParams,
  CoreThreadEventsParams,
  CoreThreadSendParams,
  CoreThreadRespondParams,
  CoreThreadUpdateParams,
  DaemonOperationInspectParams,
  DaemonOperationListParams,
  DaemonOperationInspectResult,
  DaemonOperationLogsResult,
  CoreThreadGetResult as Thread,
  SchemaCoreThreadEvent as Event,
} from "@tariboy/core-client";

function reply<R>(data: unknown, decode?: (raw: unknown) => R): R {
  const result = structuredClone(data);
  return decode ? decode(result) : (result as R);
}
const field = (Values: string[]) => ({
  Values,
  Support: "supported",
  Type: "string",
  Default: "",
  Mutable: true,
  ModelDependent: false,
});
const harness: CoreHarnessInspectResult = {
  Harness: "codex",
  Installed: true,
  Mode: "session",
  Modes: ["session"],
  Fields: {
    model: field(["standard"]),
    effort: field(["medium", "high"]),
    permission_mode: field(["ask", "default", "read-only"]),
  },
  AcceptsOnStart: true,
  Effort: "",
  ExclusiveHistory: false,
  Fork: "unsupported",
  HarnessOptions: null,
  History: "supported",
  Model: "",
  OfflineHistory: true,
  PermissionMode: "ask",
  Permissions: "supported",
  Provider: "",
  Proxy: "",
  RequiresProxyModel: false,
  Resume: "supported",
  Send: "supported",
  Steering: "",
  Terminal: "",
  Transport: "",
  VerifiedVersion: "",
  Version: "",
};

export function createTransport(
  seed: (CoreThreadCreateParams & {
    sample?: { minutes: number; answer: string };
    timestamp?: string;
  })[],
  scenario: string,
) {
  const rows = new Map<string, Thread>();
  const snapshots = new Set<() => void>();
  const changed = () => snapshots.forEach((notify) => notify());
  const streams = new Set<(batch: CoreThreadEventsParams) => void>();
  const events = new Map<string, Event[]>();
  const timers = new Map<string, ReturnType<typeof setTimeout>>();
  let nextId = 0;
  let turn = 0,
    closed = false;
  function update(row: Thread) {
    rows.set(row.id, row);
    changed();
    return row;
  }
  function create(params: CoreThreadCreateParams) {
    const id = String(++nextId);
    events.set(id, []);
    return update({
      permission_mode: "ask",
      ...params,
      id,
      status: "new",
      history: "supported",
      resume: "supported",
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString(),
    });
  }
  for (const { sample, timestamp, ...params } of seed) {
    const row = create(params);
    if (timestamp) row.created_at = row.updated_at = timestamp;
    if (!sample) continue;
    const time = new Date(Date.now() - sample.minutes * 60000).toISOString();
    const session = "session-" + row.id;
    update({
      ...row,
      session_id: session,
      run_id: "run-" + row.id,
      status: "ready",
      created_at: time,
      updated_at: time,
    });
    events.set(
      row.id,
      [
        { Kind: "user", Text: row.title + " and summarize the changes." },
        { Kind: "message", Text: sample.answer },
      ].map((item, i) => ({
        ...item,
        Seq: BigInt(i + 1),
        ItemID: "example-" + i,
        SessionID: session,
        RequestID: "sample",
        Status: "completed",
        Choices: null,
        PermissionID: "",
      })),
    );
  }
  if (scenario === "reading-position" || scenario === "multiple-permissions") {
    const row = rows.get("1")!;
    const history: Event[] = Array.from({ length: 32 }, (_, i) => ({
      Kind: i === 12 ? "tool" : "message",
      Text:
        i === 12
          ? "Review complete."
          : "Review section " +
            (i + 1) +
            (i === 13 ? "\n\n" + "unbroken".repeat(90) : "."),
      ItemID: "section-" + i,
      Seq: BigInt(i + 1),
      SessionID: "session-1",
      RequestID: "initial",
      Status: "completed",
      Detail: "Review history",
      Command: "git status",
      Choices: null,
      PermissionID: "",
    }));
    events.set(row.id, history);
    update({
      ...row,
      session_id: "session-1",
      run_id: "run-1",
      status: "ready",
    });
  }
  function finish(row: Thread) {
    clearTimeout(timers.get(row.id));
    timers.delete(row.id);
    update({
      ...row,
      status: "ready",
      request_id: undefined,
      permissions: undefined,
    });
    return {};
  }
  function send(
    row: Thread,
    { text, client_request_id }: CoreThreadSendParams,
  ) {
    const followUp = scenario === "studio" && !!row.request_id;
    if (row.request_id && !followUp) throw new RpcError(-32000, "Session busy");
    if (scenario === "send-error")
      throw new RpcError(-32000, "harness rejected request");
    const id = row.id,
      log = events.get(id)!;
    const request_id = row.request_id || "turn-" + ++turn,
      session_id = "session-" + id,
      run_id = row.run_id ?? "run-" + request_id;
    const active = {
      ...row,
      session_id,
      run_id,
      request_id,
      updated_at: new Date().toISOString(),
      status: "running",
    };
    let seq = row.run_id ? (log.at(-1)?.Seq ?? BigInt(0)) : BigInt(0);
    let gap = false;
    const lost = scenario === "lost-reply";
    function emit(
      Kind: string,
      Text: string,
      ItemID: string,
      extra?: Partial<Event>,
    ) {
      const Seq = ++seq;
      const event = {
        Kind,
        Text,
        ItemID,
        Seq,
        RequestID: request_id,
        SessionID: session_id,
        Choices: null,
        PermissionID: "",
        Status: "",
        ...extra,
      };
      log.push(event);
      if (lost && Kind === "user") return event;
      if (scenario === "reading-position" && ItemID === "missing") {
        gap = true;
        return event;
      }
      streams.forEach((receive) =>
        receive({
          id,
          run_id,
          seq: Seq,
          gap,
          events: [event],
        }),
      );
      gap = false;
      return event;
    }
    update(active);
    if (client_request_id)
      emit("user", text, followUp ? "prompt-" + seq : "prompt", {
        client_request_id,
      });
    if (followUp) return { client_request_id };
    if (lost) {
      finish(active);
      throw new ConnectionError("Lost reply");
    }
    if (scenario === "reading-position")
      emit("message", "Recovered from native history.", "missing");
    emit("delta", "Checking ", "summary");
    const tool = { Detail: "Read release notes", Command: "cat CHANGELOG.md" };
    emit("tool", "", "notes", { ...tool, Status: "running" });
    if (
      scenario === "permission-request" ||
      scenario === "multiple-permissions"
    ) {
      const permission = emit("permission", "Read release notes", "approval", {
        PermissionID: request_id,
        Choices: ["allow", "deny"],
        Category: "read",
        Detail: "CHANGELOG.md",
        Options: [
          {
            id: "allow",
            label: "Allow once",
            decision: "allow",
            scope: "once",
          },
          { id: "deny", label: "Deny once", decision: "deny", scope: "once" },
        ],
      });
      const permissions = [permission];
      if (scenario === "multiple-permissions") {
        permissions.push(
          emit("permission", "", "edit", {
            PermissionID: request_id + "-edit",
            Category: "edit",
            Detail: row.cwd + "/" + "documentation".repeat(12) + "/README.md",
            Options: [
              {
                id: "allow-session",
                decision: "allow",
                label: "Allow for this session",
                scope: "session",
              },
            ],
          }),
        );
      }
      update({ ...active, status: "permission", permissions });
    } else {
      timers.set(
        id,
        setTimeout(
          () => {
            emit("delta", "**complete**.", "summary");
            emit("result", "No pending changes.", "notes", {
              Status: "completed",
            });
            emit(
              "message",
              "Ready to publish.\n\n```ts\nconst ready = true;\n```",
              "answer",
            );
            finish(active);
          },
          scenario === "studio" ? 8000 : 1200,
        ),
      );
    }
    return { client_request_id };
  }
  if (scenario === "multiple-permissions")
    send(rows.get("1")!, { id: "1", text: "Check the release" });
  const operation: DaemonOperationInspectResult = {
    id: BigInt("9007199254740993"),
    seq: BigInt("9007199254740994"),
    title: "Build release",
    status: "failed",
    kind: "build",
    created: "",
    initiator: "operator",
    executor: "core",
    request_id: "req_build",
    diagnostic: {
      error: {
        code: "operation.failed",
        hint: "Check the project directory.",
        details: { raw: "private output" },
      },
    },
  };
  const logs: DaemonOperationLogsResult = [
    {
      operation_id: operation.id,
      seq: operation.seq,
      level: "info",
      time: "",
      message: "Files checked",
      current: operation.id,
      total: operation.seq + BigInt(1),
    },
  ];
  function page({
    limit = 20,
    offset = 0,
    query = "",
    scope = "active",
    anchor_time,
    anchor_id,
    inclusive,
  }: CoreThreadPageParams) {
    const stamp = (t: Thread) =>
      scope === "archived" ? t.archived_at! : t.updated_at;
    const ordered = [...rows.values()]
      .filter(
        (t) => scope === "all" || !!t.archived_at === (scope === "archived"),
      )
      .sort(
        (a, b) => stamp(b).localeCompare(stamp(a)) || a.id.localeCompare(b.id),
      );
    const projects = Array.from(new Set(ordered.map((t) => t.cwd))).slice(0, 4);
    const matches = ordered.filter((t) => matchesThread(t, query));
    let rank = 0;
    if (anchor_time && anchor_id) {
      rank = matches.filter(
        (t) =>
          stamp(t) > anchor_time ||
          (stamp(t) === anchor_time &&
            (t.id < anchor_id || (inclusive && t.id === anchor_id))),
      ).length;
      offset = Math.max(0, rank - limit);
      limit += rank - offset;
    }
    return {
      items: matches.slice(offset, offset + limit),
      projects,
      offset,
      rank,
      total: matches.length,
    };
  }
  function dispatch(method: string, params: unknown) {
    if (method === "daemon.operation.list")
      return (params as DaemonOperationListParams).before ? [] : [operation];
    if (
      (method === "daemon.operation.inspect" ||
        method === "daemon.operation.logs") &&
      (params as DaemonOperationInspectParams).id === operation.id
    )
      return method === "daemon.operation.inspect" ? operation : logs;
    if (method === "core.harness.list")
      return [harness, { ...harness, Harness: "claude" }];
    if (method === "core.harness.inspect")
      return {
        ...harness,
        Harness: (params as { name?: string }).name ?? harness.Harness,
        Fields: {
          ...harness.Fields,
          model: {
            ...field(
              (params as { name: string }).name === "claude"
                ? ["Sonnet", "Opus", "Haiku"]
                : [
                    "GPT-5.4",
                    "GPT-5.4 mini",
                    "GPT-5.3 Codex",
                    "GPT-5.2 Codex",
                    "GPT-5.2",
                    "GPT-5.1 Codex Max",
                    "standard",
                  ],
            ),
            Default:
              (params as { name: string }).name === "claude"
                ? "Sonnet"
                : "GPT-5.4",
          },
          effort: { ...field(["low", "medium", "high"]), Default: "medium" },
        },
      };
    if (method === "core.thread.create")
      return create(params as CoreThreadCreateParams);
    if (method === "core.agent.activity")
      return { items: [], revision: BigInt(0) };
    if (method === "core.thread.list")
      return page({ ...(params as CoreThreadPageParams), limit: 100 }).items;
    if (method === "core.thread.pending")
      return [...rows.values()].filter((t) => t.permissions?.length);
    if (method === "core.thread.page")
      return page(params as CoreThreadPageParams);
    const { id, request_id, run_id } = params as CoreThreadCancelParams;
    const row = rows.get(id);
    if (!row) throw new RpcError(-32602, "Unknown thread");
    switch (method) {
      case "core.thread.get":
        return row;
      case "core.thread.history":
        return events.get(id);
      case "core.thread.send":
        return send(row, params as CoreThreadSendParams);
      case "core.thread.respond": {
        const { permission, choice } = params as CoreThreadRespondParams;
        const request = row.permissions?.find(
          (p) => p.PermissionID === permission,
        );
        if (!request?.Options?.some((o) => o.id === choice))
          throw new RpcError(-32602, "Request changed");
        const permissions = row.permissions!.filter((p) => p !== request);
        if (!permissions.length) return finish(row);
        update({ ...row, permissions });
        return {};
      }
      case "core.thread.archive":
      case "core.thread.restore":
        update({
          ...row,
          archived_at:
            method === "core.thread.archive"
              ? (row.archived_at ?? new Date().toISOString())
              : undefined,
        });
        return {};
      case "core.thread.update":
        return update({
          ...row,
          ...(params as CoreThreadUpdateParams),
          updated_at: new Date().toISOString(),
        });
      case "core.thread.unload":
        update({ ...row, run_id: undefined, status: "unloaded" });
        return {};
      case "core.thread.remove":
        rows.delete(id);
        changed();
        return {};
      case "core.thread.cancel":
        if (
          !request_id ||
          request_id !== row.request_id ||
          run_id !== row.run_id
        )
          throw new RpcError(-32602, "Turn changed");
        return finish(row);
      default:
        throw new RpcError(-32601, "Unsupported fixture method");
    }
  }
  function check() {
    if (closed) throw new ConnectionError("Scenario reset");
  }
  const client: RpcClient = {
    async call(method, params, _version, options, decode) {
      check();
      options?.signal?.throwIfAborted();
      return reply(dispatch(method, params), decode);
    },
    async watch(method, params, next, _fail, _version, decode) {
      check();
      if (
        method !== "core.agent.activity" &&
        method !== "core.thread.list" &&
        method !== "core.thread.get" &&
        method !== "core.thread.pending" &&
        method !== "core.thread.page" &&
        method !== "daemon.operation.inspect"
      )
        throw new RpcError(-32601, "Unsupported watch");
      const publish = () => {
        try {
          next(reply(dispatch(method, params), decode));
        } catch (error) {
          _fail(error as Error);
        }
      };
      snapshots.add(publish);
      publish();
      return async () => {
        snapshots.delete(publish);
      };
    },
    async stream(method, params, cursor, next, end, _version, decode) {
      if (method !== "core.thread.watch")
        throw new RpcError(-32601, "Unsupported stream");
      const { id } = params as { id: string };
      const subscription_id = crypto.randomUUID();
      const stop = await client.watchThread<CoreThreadEventsParams>(
        { id, run_id: cursor.generation, after: cursor.after },
        (batch) => {
          next({
            subscription_id,
            generation: batch.run_id,
            seq: batch.seq,
            gap: batch.gap,
            events: (batch.events ?? []).map((event) => reply(event, decode)),
          });
        },
        (error) => end({ reason: "error", error }),
      );
      return async () => {
        await stop();
        end({ reason: "unsubscribe" });
      };
    },
    async watchThread({ id, run_id, after }, next, _fail, _version, decode) {
      check();
      const receive = (batch: CoreThreadEventsParams) => {
        if (batch.id === id) next(reply(batch, decode));
      };
      streams.add(receive);
      const log = events.get(id);
      const generation = rows.get(id)?.run_id;
      if (
        (scenario === "lost-reply" || scenario === "studio") &&
        generation &&
        log?.length
      ) {
        const changed = !!run_id && run_id !== generation;
        const start = log.findLastIndex((e) => e.Seq === BigInt(1));
        receive({
          id,
          run_id: generation,
          seq: log.at(-1)!.Seq,
          gap: changed,
          events: log
            .slice(start)
            .filter((e) => changed || e.Seq > (after ?? BigInt(0))),
        });
      }
      return async () => {
        streams.delete(receive);
      };
    },
  };
  return {
    client,
    close() {
      closed = true;
      timers.forEach((timer) => clearTimeout(timer));
      timers.clear();
      snapshots.clear();
      streams.clear();
    },
  };
}
