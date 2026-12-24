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

const thread: CoreThreadGetResult = {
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
    Detail: thread.cwd + "/README.md",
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
  interrupted,
  status = "ready",
  delivery,
}: {
  status?: string;
  interrupted?: boolean;
  delivery?: { text: string; error?: Error };
}) {
  const [draft, setDraft] = useState("");
  const [pending, setPending] = useState(delivery);
  const [current, setThread] = useState<CoreThreadGetResult>({
    permissions: status === "permission" ? permissions : undefined,
    ...thread,
    status,
    request_id: status === "permission" ? "request" : undefined,
  });
  const [source] = useState<ConversationSource>(() => ({
    get: async () => thread,
    history: async () =>
      interrupted
        ? Array.from({ length: 40 }, (_, i) =>
            event("message", "Reviewing file " + (i + 1), String(i)),
          )
        : entries,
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
    <div style={{ height: "100dvh" }}>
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
        cancel={() => setThread({ ...thread, request_id: undefined })}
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
