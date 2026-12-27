import { useState } from "react";
import { ConnectionError, RpcError } from "@tariboy/client";
import {
  useConversation,
  type ConversationSource,
} from "@tariboy/conversation";
import type {
  CoreThreadGetResult,
  SchemaCoreThreadEvent,
} from "@tariboy/core-client";
import { ConversationView } from "./conversation";

export default { title: "Threads/Conversation", excludeStories: ["Preview"] };

const sample: CoreThreadGetResult = {
  id: "review",
  title: "Thread permissions",
  harness: "codex",
  model: "Standard",
  effort: "Medium",
  cwd: "/projects/studio/desktop/experiments/accessibility/regression-checks",
  status: "ready",
  session_id: "review-session",
  run_id: "run",
  created_at: "",
  updated_at: "",
  history: "supported",
  resume: "supported",
};
function event(
  Kind: string,
  Text: string,
  ItemID: string,
): SchemaCoreThreadEvent {
  return {
    Kind,
    Text,
    ItemID,
    Choices: null,
    PermissionID: "",
    RequestID: "request",
    SessionID: "review-session",
    Seq: BigInt(0),
    Status: "",
  };
}
const permissions: SchemaCoreThreadEvent[] = [
  {
    ...event("permission", "", "read"),
    PermissionID: "1",
    Category: "read",
    Detail: sample.cwd + "/README.md",
    Options: [
      { id: "allow", label: "Allow once", decision: "allow", scope: "once" },
      { id: "deny", label: "Deny once", decision: "deny", scope: "once" },
    ],
  },
  {
    ...event("permission", "", "edit"),
    PermissionID: "2",
    Category: "edit",
    Options: [
      {
        id: "allow_session",
        label: "Allow for this session",
        decision: "allow",
        scope: "session",
      },
    ],
  },
];
const entries = [
  event("user", "Which actions need a permission check?", "question"),
  {
    ...event("tool", "", "search"),
    Detail: "Read thread commands",
    Command: "cat core/thread_commands.go",
    Status: "completed",
  },
  event(
    "message",
    "Use **Respond** for a pending request. Cancel only the active turn.\n\n```ts\nawait thread.cancel({ id, run_id, request_id })\n```",
    "answer",
  ),
];

export function Preview({
  thread = sample,
  interrupted,
  status = "ready",
  reason,
  rows = entries,
  loading,
  delivery,
}: {
  thread?: CoreThreadGetResult;
  status?: string;
  reason?: string;
  interrupted?: boolean;
  loading?: boolean;
  rows?: SchemaCoreThreadEvent[];
  delivery?: { text: string; error?: Error };
}) {
  const [draft, setDraft] = useState("");
  const [pending, setPending] = useState(delivery);
  const [current, setThread] = useState<CoreThreadGetResult>({
    permissions: status === "permission" ? permissions : undefined,
    ...thread,
    status,
    reason,
    request_id: ["permission", "generating", "cancelling"].includes(status)
      ? "request"
      : undefined,
  });
  const [source] = useState<ConversationSource>(() => ({
    get: async () => thread,
    history: async () =>
      loading
        ? new Promise<never>(() => {})
        : interrupted
          ? Array.from({ length: 40 }, (_, i) =>
              event("message", "Reviewing file " + (i + 1), String(i)),
            )
          : rows,
    watchEvents: async (_, _next, fail) => {
      if (interrupted) fail(new ConnectionError("Lost connection"));
      return async () => {};
    },
    send: async ({ client_request_id }) => {
      setPending(undefined);
      return { client_request_id };
    },
    cancel: async () => ({}),
  }));
  const model = useConversation(
    { id: thread.id, serverId: "a", profileId: "preview", current },
    source,
  );
  return (
    <div style={{ height: "100dvh", background: "var(--tb-color-canvas)" }}>
      <ConversationView
        thread={current}
        server="Studio A"
        model={
          pending
            ? {
                ...model,
                delivery: { ...pending, requestId: "preview" },
                dismiss: () => setPending(undefined),
              }
            : model
        }
        cancel={() => setThread({ ...thread, reason: "interrupted" })}
        decisions={{
          refresh: async () => current,
          respond: async ({ permission }) => {
            const remaining = current.permissions?.filter(
              (event) => event.PermissionID !== permission,
            );
            setThread(
              remaining?.length
                ? { ...current, permissions: remaining }
                : thread,
            );
          },
        }}
        draft={draft}
        setDraft={setDraft}
      />
    </div>
  );
}

export const Completed = () => <Preview />;
export const LongModel = () => (
  <Preview
    thread={{
      ...sample,
      harness: "opencode",
      model: "kimi-code-plan-global/kimi-for-coding",
      effort: "low",
    }}
  />
);
export const Interrupted = () => <Preview interrupted />;
export const Permission = () => <Preview status="permission" />;
export const PermissionOffline = () => (
  <Preview status="permission" interrupted />
);
export const Sending = () => (
  <Preview delivery={{ text: "Check the session ID" }} />
);
export const Failed = () => (
  <Preview
    delivery={{
      text: "Try a follow-up",
      error: new RpcError(-32000, "Session busy"),
    }}
  />
);
export const Unknown = () => (
  <Preview
    delivery={{
      text: "Check the session ID",
      error: new ConnectionError("Lost connection"),
    }}
  />
);

const question = entries[0]!;
const partial = event(
  "delta",
  "The action is allowed only after **approval**. The next step is to check the",
  "answer",
);
const failure = {
  ...event("error", "", "model-error"),
  Status: "failed",
  Detail: "model_not_found",
};
export const Empty = () => <Preview rows={[]} status="new" />;
export const Starting = () => <Preview status="starting" />;
export const LoadingHistory = () => <Preview loading />;
export const WaitingForReply = () => (
  <Preview status="generating" rows={[question]} />
);
export const Streaming = () => (
  <Preview status="generating" rows={[question, partial]} />
);
export const RunningTool = () => (
  <Preview
    status="generating"
    rows={[question, { ...entries[1]!, Status: "inProgress" }]}
  />
);
export const Stopping = () => (
  <Preview status="cancelling" rows={[question, partial]} />
);
export const Stopped = () => (
  <Preview reason="cancelled" rows={[question, partial]} />
);
export const ModelUnavailable = () => <Preview rows={[question, failure]} />;
export const Recovered = () => (
  <Preview
    rows={[
      question,
      failure,
      event("user", question.Text, "retry"),
      ...entries.slice(1),
    ]}
  />
);
const history = Array.from({ length: 75 }, (_, n) =>
  event(
    n % 2 ? "user" : "message",
    "Review item " + (n + 1) + " in the access checklist.",
    String(n),
  ),
);
export const WaitingInLongHistory = () => (
  <Preview status="generating" rows={[...history, question]} />
);
export const StreamingInLongHistory = () => (
  <Preview status="generating" rows={[...history, question, partial]} />
);
export const LongHistory = () => (
  <Preview
    rows={[
      ...history,
      ...entries,
      event(
        "message",
        "## Results\n\n- **Read** permissions cover one path.\n- **Edit** permissions are checked again.\n\n```ts\nconst result = await client.core.thread.respond({ id: thread.id, permission: request.PermissionID, choice: option.id });\n```",
        "example",
      ),
    ]}
  />
);
