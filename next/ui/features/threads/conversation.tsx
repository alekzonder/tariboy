import {
  createContext,
  useContext,
  useEffect,
  memo,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import {
  createCoreClient,
  type CoreThreadGetResult,
} from "@tariboy/core-client";
import type { useConversation, ConversationItem } from "@tariboy/conversation";
import {
  IconButton,
  Activity,
  Skeleton,
  Spinner,
  Button,
  Composer,
  ComposerArea,
  EmptyState,
  HarnessMark,
  JumpToLatest,
  MarkdownReply,
  Prompt,
  SendButton,
  TurnButton,
  Session,
  ToolStep,
  ValidationMessage,
} from "@tariboy/design-system";
import {
  useConnection,
  useMutation,
  useRpcClient,
  useServers,
  useWatch,
  useWorkspaceContext,
} from "@tariboy/ui-sdk";
import { Folder, X } from "lucide-react";
import {
  serverName,
  threadCancel,
  threadRespond,
  threadGet,
  useSeen,
} from "./api";
import { ActionError, Permissions, type DecisionActions } from "./permissions";
import {
  useFiles,
  useUpload,
  useBatches,
  confirmedBatch,
  type FirstAttachments,
} from "./attachments";
import { rejected, useDraft } from "./delivery";
import { useThreadConversation } from "./source";

export const InitialPrompt = createContext<
  | { text: string; attachments?: FirstAttachments; consumed: () => void }
  | undefined
>(undefined);

export function Thread() {
  const { serverId, params } = useWorkspaceContext();
  const { profileId, status, apis } = useConnection(serverId!);
  const {
    data: current,
    stale,
    error,
    isLoading,
  } = useWatch(threadGet, { id: params.id }, { serverId: serverId! });
  const paused = !!stale || status !== "connected" || !current;
  const model = useThreadConversation(
    serverId!,
    profileId ?? "",
    params.id,
    current,
    paused,
    status === "connected" && !!error && !current,
  );
  const thread =
    (current && model.thread) ??
    (status === "offline" || status === "connecting" || isLoading
      ? model.thread
      : undefined);
  const initial = useContext(InitialPrompt);
  const server = serverName(useServers(), serverId!);
  const cwd = thread?.cwd ?? initial?.attachments?.cwd ?? "";
  const selection = useFiles(
    serverId!,
    server,
    JSON.stringify([params.id, cwd]),
    cwd,
  );
  const [draft, setDraft] = useDraft(serverId!, params.id);
  const restored = useRef(false);
  useLayoutEffect(() => {
    if (!initial) return;
    if (initial.attachments?.cwd === cwd && !restored.current) {
      restored.current = true;
      setDraft(initial.text);
      selection.change(initial.attachments.files);
    }
    if (status !== "connected" || stale) {
      if (!initial.attachments) setDraft((draft) => draft || initial.text);
      initial.consumed();
    }
  }, [initial, selection, cwd, setDraft, status, stale]);
  if (!thread && profileId && apis.core && status !== "connected")
    return (
      <Session>
        <EmptyState title="Reconnect to load this conversation" />
        <ComposerArea meta={server}>
          <Composer
            label="Message"
            value={draft}
            change={setDraft}
            placeholder="Write a draft"
            submit={() => {}}
          >
            <SendButton label="Send" disabled />
          </Composer>
        </ComposerArea>
      </Session>
    );
  if (!thread && isLoading && !error)
    return (
      <Session>
        <div className="messages">
          <div className="column">
            {initial && !initial.attachments ? (
              <Prompt>{initial.text}</Prompt>
            ) : (
              <Skeleton label="Loading thread…" rows={3} />
            )}
          </div>
        </div>
        <ComposerArea
          meta={initial ? <span role="status">Preparing thread…</span> : server}
        >
          <Composer
            label="Preparing message"
            value={draft}
            change={setDraft}
            placeholder="Write a draft"
            disabled
            submit={() => {}}
          >
            <SendButton label="Send" disabled busy={!!initial} />
          </Composer>
        </ComposerArea>
      </Session>
    );
  if (!thread || !profileId)
    return (
      <Session empty>
        <EmptyState title={error ? "Server unavailable" : "Thread not found"}>
          {error?.message !== "Server unavailable" && error?.message}
        </EmptyState>
      </Session>
    );
  return (
    <ConnectedThread
      key={JSON.stringify([serverId, profileId, thread.id, thread.cwd])}
      server={server}
      selection={selection}
      draft={draft}
      setDraft={setDraft}
      serverId={serverId!}
      model={model}
      paused={paused}
      thread={thread}
    />
  );
}

function ConnectedThread({
  draft,
  setDraft,
  server,
  selection,
  serverId,
  model,
  paused,
  thread,
}: {
  server: string;
  selection: ReturnType<typeof useFiles>;
  draft: string;
  setDraft: (text: string) => void;
  serverId: string;
  model: Model;
  paused: boolean;
  thread: CoreThreadGetResult;
}) {
  useSeen(serverId, thread, true);

  const respond = useMutation(threadRespond, {
    serverId,
    strategy: "confirmed",
  });
  const rpc = useRpcClient(serverId);
  const cancel = useMutation(threadCancel, { serverId, strategy: "pending" });
  return (
    <ConversationView
      thread={thread}
      paused={paused}
      server={server}
      selection={selection}
      decisions={{
        respond: respond.mutate,
        isPending: respond.isPending,
        refresh: (params) => createCoreClient(rpc).core.thread.get(params),
      }}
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

const Item = memo(function Item({
  batch,
  item,
  id,
  expanded,
}: {
  batch?: ReturnType<typeof confirmedBatch>;
  item: ConversationItem;
  id: string;
  expanded: Set<string>;
}) {
  if (item.Kind === "user")
    return (
      <Prompt attachments={batch?.files}>
        {batch ? item.Text.slice(0, -batch.suffix.length - 2) : item.Text}
      </Prompt>
    );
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
          open={expanded.has(id)}
          onToggle={(open) => {
            if (open) expanded.add(id);
            else expanded.delete(id);
          }}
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
function Feed({
  paused,
  batches,
  model,
  title,
  requests,
  pending,
}: {
  pending?: { text: string; attachments?: { files: File[] } };
  model: Model;
  title: string;
  paused: boolean;
  batches?: ReturnType<typeof useBatches>;
  requests: React.ReactNode;
}) {
  const cards = useRef<HTMLDivElement>(null);
  const feed = useRef<HTMLDivElement>(null);
  const [hidden, setHidden] = useState<{
    card: HTMLElement;
    index: number;
    snapshot: Model["permissions"];
  }>();
  const index = hidden?.snapshot === model.permissions ? hidden.index : -1;
  const request = model.permissions[index];
  useLayoutEffect(() => {
    const container = cards.current;
    if (!container || !window.IntersectionObserver) return;
    const outside = new WeakSet<Element>();
    let active = true;
    const update = () => {
      if (!active) return;
      // Cards can leave the viewport in reverse order when scrolling up.
      const card = Array.from(container.children).find((el) => outside.has(el));
      setHidden(
        card instanceof HTMLElement
          ? {
              card,
              index: Number(card.dataset.index),
              snapshot: model.permissions,
            }
          : undefined,
      );
    };
    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) outside.delete(entry.target);
          else outside.add(entry.target);
        }
        update();
      },
      { root: feed.current },
    );
    for (const card of container.children) observer.observe(card);
    // A successful response may remove a hidden card before the next watch.
    const changes = new MutationObserver(update);
    changes.observe(container, { childList: true });
    return () => {
      active = false;
      changes.disconnect();
      observer.disconnect();
    };
  }, [model.permissions]);
  const column = useRef<HTMLDivElement>(null);
  const { ids, items, isLoading, notice, reading } = model;
  const [more, setMore] = useState(reading.more);
  function bottom() {
    const el = feed.current;
    if (el) el.scrollTop = el.scrollHeight;
    reading.following = true;
    reading.more = false;
    setMore(false);
  }
  function remember(el: HTMLDivElement) {
    if (el.scrollHeight - el.scrollTop - el.clientHeight <= 2) {
      reading.following = true;
      reading.more = false;
      return;
    }
    reading.following = false;
    reading.top = el.scrollTop;
    const top = el.getBoundingClientRect().top;
    const children = column.current!.children;
    const index = ids.findIndex(
      (_, i) => children[i + 1].getBoundingClientRect().bottom > top,
    );
    reading.anchor = ids[index] ?? "";
    if (reading.anchor)
      reading.offset = children[index + 1].getBoundingClientRect().top - top;
  }
  // A route change can unmount the feed before queued scroll and toggle events.
  const saveOnLeave = useEffectEvent(() => {
    const el = feed.current;
    const rows = column.current?.children;
    if (!el || !rows) return;
    if (el.clientHeight) remember(el);
    reading.expanded.clear();
    ids.forEach((id, index) => {
      const row = rows[index + 1];
      if (row instanceof HTMLDetailsElement && row.open)
        reading.expanded.add(id);
    });
  });
  useLayoutEffect(() => () => saveOnLeave(), [paused]);
  useLayoutEffect(() => {
    if (typeof ResizeObserver === "undefined") return;
    const el = feed.current!;
    const observer = new ResizeObserver(() => {
      if (reading.following) el.scrollTop = el.scrollHeight;
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [reading]);
  useLayoutEffect(() => {
    const el = feed.current!;
    if (reading.following) {
      bottom();
      return;
    }
    // Hold the first visible item in place even when history inserts earlier rows.
    const index = ids.indexOf(reading.anchor);
    const anchor = index >= 0 ? column.current!.children[index + 1] : undefined;
    el.scrollTop = anchor
      ? el.scrollTop +
        anchor.getBoundingClientRect().top -
        el.getBoundingClientRect().top -
        reading.offset
      : reading.top;
    setMore(reading.more);
  }, [
    items,
    batches,
    isLoading,
    notice,
    reading,
    model.permissions.length,
    pending,
  ]);
  return (
    <div className="feed-shell">
      {notice && (
        <p
          role="status"
          style={{
            padding: "var(--tb-space-8) var(--tb-space-12)",
            fontSize: "var(--tb-text-caption)",
          }}
        >
          {notice}
        </p>
      )}
      <div
        ref={feed}
        className="messages"
        role="region"
        aria-label="Conversation"
        tabIndex={0}
        onScroll={(e) => {
          remember(e.currentTarget);
          if (reading.following) setMore(false);
        }}
      >
        <div
          ref={column}
          className="column"
          style={{ overflowWrap: "anywhere" }}
        >
          <h1
            style={{
              fontSize: "var(--tb-text-panel)",
              letterSpacing: "normal",
            }}
          >
            {title}
          </h1>
          {ids.map((id) => (
            <Item
              key={id}
              id={id}
              expanded={reading.expanded}
              item={items.get(id)!}
              batch={confirmedBatch(items.get(id)!, batches)}
            />
          ))}
          {pending ? (
            <Prompt>
              {[
                pending.text,
                ...(pending.attachments?.files.map((file) => file.name) ?? []),
              ]
                .filter(Boolean)
                .join("\n")}
            </Prompt>
          ) : (
            isLoading &&
            !ids.length &&
            !notice && <Skeleton label="Loading conversation…" rows={3} />
          )}
          {requests && (
            <div ref={cards} tabIndex={-1}>
              {requests}
            </div>
          )}
        </div>
      </div>
      {more && !request && <JumpToLatest onClick={bottom} />}
      {hidden && request && (
        <Button
          className="review-request"
          variant="outlined"
          onClick={() => {
            hidden.card.scrollIntoView({ block: "start" });
            hidden.card.focus({ preventScroll: true });
          }}
        >
          Review {request.Category || "permission"} · {index + 1} of{" "}
          {model.permissions.length}
          <span>{request.Detail?.trim() || "Tool details unavailable"}</span>
        </Button>
      )}
    </div>
  );
}

const harnessNames: Record<string, string> = {
  codex: "Codex",
  claude: "Claude Code",
  opencode: "OpenCode",
};

export function ConversationView({
  paused = false,
  selection,
  thread,
  server,
  model,
  draft,
  setDraft,
  cancel,
  cancelling,
  cancelError,
  decisions,
}: {
  thread: CoreThreadGetResult;
  server: string;
  model: Model;
  draft: string;
  setDraft: (text: string) => void;
  selection?: ReturnType<typeof useFiles>;
  paused?: boolean;
  cancel: () => void;
  cancelling?: boolean;
  cancelError?: Error | null;
  decisions?: DecisionActions;
}) {
  const input = useRef<HTMLTextAreaElement>(null);
  const { delivery, activeTurn, permissions } = model;
  const harness = harnessNames[thread.harness] ?? thread.harness;
  const waiting = permissions.length > 0 || thread.status === "permission";
  const stopping = cancelling || thread.status === "cancelling";
  const files = selection?.files ?? [];
  const fileCount = delivery?.attachments?.files.length ?? files.length;
  const blocked =
    paused || model.isLoading || !!model.streamError || !!stopping;
  const upload = useUpload(thread, model, selection, blocked, setDraft, paused);
  const batches = useBatches(selection?.api, thread.id, model.items);
  const initial = useContext(InitialPrompt);
  const sending = !!delivery && !delivery.error;
  const preparing = !!initial && !delivery;
  const started = useRef(false);
  useEffect(() => {
    if (!initial || started.current || model.isLoading) return;
    started.current = true;
    initial.consumed();
    if (initial.attachments) {
      if (!blocked && !activeTurn && initial.attachments.cwd === thread.cwd)
        void upload.send(initial.text, initial.attachments.files);
    } else if (blocked) setDraft(initial.text);
    else void model.send(initial.text);
  }, [initial, model, setDraft, upload, blocked, activeTurn, thread.cwd]);
  const content = draft.trim() || files.length || selection?.missing;
  const canSend =
    !delivery &&
    !initial &&
    !blocked &&
    !upload.uploading &&
    !selection?.blocked &&
    !!content;
  function submit() {
    if (!canSend) return;
    if (files.length) void upload.send(draft, files);
    else {
      void model.send(draft);
      setDraft("");
    }
    input.current?.focus();
  }
  const differentProject =
    !!delivery?.attachments && delivery.attachments.cwd !== thread.cwd;
  function retry() {
    if (!delivery || differentProject) return;
    if (delivery.attachments)
      void upload.send(delivery.text, delivery.attachments.files, delivery);
    else void model.send(delivery.text);
    input.current?.focus();
  }
  function edit() {
    if (
      !delivery ||
      draft ||
      files.length ||
      selection?.missing ||
      differentProject
    )
      return;
    setDraft(delivery.text);
    if (delivery.attachments) upload.change(delivery.attachments.files);
    model.dismiss();
    input.current?.focus();
  }
  return (
    <Session>
      <Feed
        paused={paused}
        batches={batches}
        model={model}
        pending={delivery ?? (!initial?.attachments ? initial : undefined)}
        requests={
          permissions.length && decisions ? (
            <Permissions
              {...decisions}
              id={thread.id}
              permissions={permissions}
              server={server}
              disabled={decisions.isPending || blocked}
              respond={(params) => {
                input.current?.focus({ preventScroll: true });
                return decisions.respond(params);
              }}
            />
          ) : null
        }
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
            {sending ||
            preparing ||
            stopping ||
            upload.uploading ||
            (!paused && model.sent) ? (
              <span className="delivery-status" role="status">
                {sending ? (
                  "Sending…"
                ) : preparing ? (
                  "Preparing thread…"
                ) : stopping ? (
                  <>
                    <Spinner />
                    Cancelling…
                  </>
                ) : upload.uploading ? (
                  <>
                    <Spinner />
                    Uploading {fileCount} {fileCount === 1 ? "file" : "files"}{" "}
                    to {server}…
                  </>
                ) : (
                  model.sent
                )}
              </span>
            ) : delivery?.error && !activeTurn ? null : (
              <Activity
                state={paused ? "stale" : thread.status}
                busy={!paused && !!activeTurn && !waiting}
              />
            )}
          </>
        }
      >
        {!paused && model.streamError && (
          <ValidationMessage>{model.streamError}</ValidationMessage>
        )}
        {!stopping && waiting && (
          <p role="status" style={{ marginBottom: "var(--tb-space-10)" }}>
            Waiting for permission
          </p>
        )}
        {cancelError && (
          <ActionError
            error={cancelError}
            server={server}
            message="Could not confirm cancellation. Check the current turn."
          />
        )}
        {delivery?.error && (
          <div
            style={{
              overflowWrap: "anywhere",
              marginBlock: "var(--tb-space-10)",
            }}
          >
            <ActionError
              error={delivery.error}
              server={server}
              message={
                rejected(delivery.error)
                  ? delivery.attachments &&
                    delivery.error.message ===
                      "unsupported harness operation or setting"
                    ? "Unload the idle session before retrying attachments."
                    : "Failed to send · " + delivery.error.message
                  : "Delivery status unknown. Check the conversation before sending again."
              }
            />
            <div
              className="line"
              style={{
                flexWrap: "wrap",
                justifyContent: "flex-start",
                marginBlockStart: "var(--tb-space-8)",
              }}
            >
              {rejected(delivery.error) && !differentProject && (
                <Button
                  variant="outlined"
                  disabled={
                    blocked ||
                    upload.uploading ||
                    (!!delivery.attachments && !selection?.api)
                  }
                  onClick={retry}
                >
                  Retry
                </Button>
              )}
              <Button
                variant="outlined"
                onClick={edit}
                disabled={
                  !!draft ||
                  !!files.length ||
                  !!selection?.missing ||
                  differentProject ||
                  upload.uploading
                }
              >
                Edit
              </Button>
              <Button
                variant="outlined"
                onClick={() => {
                  upload.cancel();
                  model.dismiss();
                  input.current?.focus();
                }}
              >
                Dismiss
              </Button>
            </div>
          </div>
        )}
        {upload.ready && <p role="status">Files uploaded. Review and send.</p>}
        {upload.review && (
          <ValidationMessage>
            Activity changed. Review your message before sending.
          </ValidationMessage>
        )}
        {upload.error && (
          <div className="attachment-warning">
            <ValidationMessage>{upload.error}</ValidationMessage>
            <Button
              variant="outlined"
              disabled={blocked || !selection?.api}
              onClick={delivery ? retry : submit}
            >
              Retry upload
            </Button>
          </div>
        )}
        <Composer
          disabled={(upload.uploading && !upload.interrupted) || !!initial}
          attachments={
            selection && {
              ...selection,
              locked: upload.uploading,
              change: upload.change,
            }
          }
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
          {upload.uploading ? (
            <IconButton
              variant="send"
              icon={X}
              label="Cancel upload"
              onClick={upload.cancel}
            />
          ) : activeTurn && !content && !sending && !preparing ? (
            <TurnButton
              stopping={stopping}
              disabled={blocked}
              cancel={() => {
                cancel();
                input.current?.focus();
              }}
            />
          ) : (
            <SendButton
              label="Send"
              busy={sending || preparing}
              disabled={!canSend}
            />
          )}
        </Composer>
      </ComposerArea>
    </Session>
  );
}
