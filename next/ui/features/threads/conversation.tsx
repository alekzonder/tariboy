import { memo, useLayoutEffect, useRef, useState } from "react";
import type { CoreThreadGetResult } from "@tariboy/core-client";
import { useConversation, type ConversationItem } from "@tariboy/conversation";
import {
  Activity,
  Button,
  Composer,
  ComposerArea,
  EmptyState,
  HarnessMark,
  IconButton,
  JumpToLatest,
  MarkdownReply,
  Prompt,
  SendButton,
  Session,
  ToolStep,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  useConnection,
  useMutation,
  usePreference,
  useServers,
  useWatch,
  useWorkspaceContext,
} from "@tariboy/ui-sdk";
import { Folder, Square } from "lucide-react";
import { serverName, threadCancel, threadList, useSeen } from "./api";
import { rejected, useThreadSource } from "./source";

export function Thread() {
  const { serverId, params } = useWorkspaceContext();
  const { profileId } = useConnection(serverId!);
  const { data, error, isLoading } = useWatch(
    threadList,
    {},
    { serverId: serverId! },
  );
  const thread = data?.find((t) => t.id === params.id);
  if (!thread || !profileId)
    return (
      <Session empty>
        <EmptyState
          title={
            error
              ? "Server unavailable"
              : isLoading
                ? "Loading thread…"
                : "Thread not found"
          }
        >
          {error?.message}
        </EmptyState>
      </Session>
    );
  return (
    <ConnectedThread
      key={JSON.stringify([serverId, profileId, thread.id])}
      serverId={serverId!}
      profileId={profileId}
      thread={thread}
    />
  );
}

function ConnectedThread({
  serverId,
  profileId,
  thread,
}: {
  serverId: string;
  profileId: string;
  thread: CoreThreadGetResult;
}) {
  useSeen(serverId, thread, true);
  const source = useThreadSource(serverId);
  const model = useConversation(
    { serverId, profileId, id: thread.id, current: thread },
    source,
  );
  const [draft, setDraft] = usePreference("draft/" + thread.id, "", {
    scope: "server",
    serverId,
  });
  const cancel = useMutation(threadCancel, { serverId, strategy: "pending" });
  return (
    <ConversationView
      thread={thread}
      server={serverName(useServers(), serverId)}
      model={model}
      draft={draft}
      setDraft={setDraft}
      cancelling={cancel.isPending}
      cancelError={cancel.error}
      cancel={() => {
        if (model.activeTurn && !cancel.isPending)
          void cancel.mutate(model.activeTurn).catch(() => {});
      }}
    />
  );
}

const Item = memo(function Item({ item }: { item: ConversationItem }) {
  if (item.Kind === "user") return <Prompt>{item.Text}</Prompt>;
  if ("Status" in item) {
    if (item.Kind === "error")
      return (
        <ValidationMessage>
          {item.Status === "rejected"
            ? "The harness rejected this message."
            : item.Status === "uncertain"
              ? "Delivery status unknown. Check the conversation before sending again."
              : "The harness could not complete this turn."}
        </ValidationMessage>
      );
    if (item.Kind === "tool")
      return (
        <ToolStep
          kind="command"
          title={[item.Detail || "Tool call", item.Status]
            .filter(Boolean)
            .join(" · ")}
          text={[item.Command, item.Call, item.Text, item.OutputPreview]
            .filter(Boolean)
            .join("\n")}
        />
      );
  }
  return <MarkdownReply>{item.Text}</MarkdownReply>;
});

type Model = ReturnType<typeof useConversation>;
function Feed({ model, title }: { model: Model; title: string }) {
  const feed = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const [more, setMore] = useState(false);
  const { ids, items, isLoading, notice } = model;
  function bottom() {
    const el = feed.current;
    if (el) el.scrollTop = el.scrollHeight;
    following.current = true;
    setMore(false);
  }
  useLayoutEffect(() => {
    if (following.current) bottom();
    else setMore(true);
  }, [items]);
  return (
    <div className="feed-shell">
      <div
        ref={feed}
        className="messages"
        role="region"
        aria-label="Conversation"
        tabIndex={0}
        onScroll={(e) => {
          const el = e.currentTarget;
          following.current =
            el.scrollHeight - el.scrollTop - el.clientHeight < 30;
          if (following.current) setMore(false);
        }}
      >
        <div className="column" style={{ overflowWrap: "anywhere" }}>
          <h1
            style={{
              fontSize: "var(--tb-text-panel)",
              letterSpacing: "normal",
            }}
          >
            {title}
          </h1>
          {isLoading && <p role="status">Loading conversation…</p>}
          {notice && <p role="status">{notice}</p>}
          {ids.map((id) => (
            <Item key={id} item={items.get(id)!} />
          ))}
        </div>
      </div>
      {more && <JumpToLatest onClick={bottom} />}
    </div>
  );
}

const harnessNames: Record<string, string> = {
  codex: "Codex",
  claude: "Claude Code",
  opencode: "OpenCode",
};

export function ConversationView({
  thread,
  server,
  model,
  draft,
  setDraft,
  cancel,
  cancelling,
  cancelError,
}: {
  thread: CoreThreadGetResult;
  server: string;
  model: Model;
  draft: string;
  setDraft: (text: string) => void;
  cancel: () => void;
  cancelling?: boolean;
  cancelError?: Error | null;
}) {
  const input = useRef<HTMLTextAreaElement>(null);
  const { delivery, activeTurn, permissions } = model;
  const harness = harnessNames[thread.harness] ?? thread.harness;
  const waiting = permissions.length > 0 || thread.status === "permission";
  const stopping = cancelling || thread.status === "cancelling";
  const canSend =
    !delivery &&
    !model.isLoading &&
    !model.streamError &&
    !stopping &&
    !!draft.trim();
  function submit() {
    if (!canSend) return;
    void model.send(draft);
    setDraft("");
    input.current?.focus();
  }
  function edit() {
    if (!delivery || draft) return;
    setDraft(delivery.text);
    model.dismiss();
    input.current?.focus();
  }
  return (
    <Session>
      <Feed
        model={model}
        title={thread.title || thread.native_title || "Untitled thread"}
      />
      <ComposerArea
        meta={
          <>
            <Folder aria-hidden style={{ flexShrink: 0 }} />
            <span
              title={server + " · " + thread.cwd}
              style={{
                flex: 1,
                minWidth: 0,
                overflow: "hidden",
                whiteSpace: "nowrap",
                textOverflow: "ellipsis",
              }}
            >
              {server} · {thread.cwd}
            </span>
            <Activity state={thread.status} />
          </>
        }
      >
        {model.streamError && (
          <ValidationMessage>{model.streamError}</ValidationMessage>
        )}
        {stopping ? (
          <p role="status">Cancelling…</p>
        ) : (
          waiting && (
            <p role="status" style={{ marginBottom: "var(--tb-space-10)" }}>
              Waiting for permission
            </p>
          )
        )}
        {cancelError && (
          <ValidationMessage>
            Could not confirm cancellation. Check the current turn.
          </ValidationMessage>
        )}
        {delivery && (
          <div
            style={{
              overflowWrap: "anywhere",
              marginBlock: "var(--tb-space-10)",
            }}
          >
            <div
              style={{
                maxHeight: "12vh",
                overflow: "auto",
                whiteSpace: "pre-wrap",
              }}
            >
              {delivery.text}
            </div>
            {delivery.error ? (
              <>
                <ValidationMessage>
                  {rejected(delivery.error)
                    ? "Failed to send · " + delivery.error.message
                    : "Delivery status unknown. Check the conversation before sending again."}
                </ValidationMessage>
                {rejected(delivery.error) && (
                  <Button
                    variant="outlined"
                    disabled={
                      !!model.streamError || model.isLoading || stopping
                    }
                    onClick={() => {
                      void model.send(delivery.text);
                      input.current?.focus();
                    }}
                  >
                    Retry
                  </Button>
                )}
                <Button variant="outlined" onClick={edit} disabled={!!draft}>
                  Edit
                </Button>
                <Button
                  variant="outlined"
                  onClick={() => {
                    model.dismiss();
                    input.current?.focus();
                  }}
                >
                  Dismiss
                </Button>
              </>
            ) : (
              <p role="status">Sending…</p>
            )}
          </div>
        )}
        <Composer
          label="Message"
          value={draft}
          change={setDraft}
          submit={submit}
          inputRef={input}
          placeholder={
            model.ids.length ? "Ask a follow-up" : "Send your first message"
          }
        >
          <HarnessMark name={harness} />
          <strong>{harness}</strong>
          <span
            style={{
              minWidth: 0,
              overflow: "hidden",
              whiteSpace: "nowrap",
              textOverflow: "ellipsis",
            }}
          >
            {[thread.model, thread.effort].filter(Boolean).join(" · ")}
          </span>
          {activeTurn && (
            <IconButton
              icon={Square}
              label={stopping ? "Cancelling…" : "Cancel turn"}
              disabled={stopping}
              onClick={() => {
                cancel();
                input.current?.focus();
              }}
            />
          )}
          <SendButton label="Send" disabled={!canSend} />
        </Composer>
      </ComposerArea>
    </Session>
  );
}
