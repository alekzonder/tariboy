import {
  useEnvironment,
  type EnvironmentControls,
  type FirstResources,
} from "./environment";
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
  type CoreThreadSendParams,
} from "@tariboy/core-client";
import type { useConversation, ConversationItem } from "@tariboy/conversation";
import {
  IconButton,
  Activity,
  Skeleton,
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
  type ReadResult,
  useConnection,
  useMutation,
  useRpcClient,
  useServers,
  useWatch,
  useWorkspaceContext,
} from "@tariboy/ui-sdk";
import { Check, ChevronDown, Folder, X } from "lucide-react";
import {
  serverName,
  threadCancel,
  ThreadNotifications,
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
import { busy, useChatStatus } from "./chat-status";
import { rejected, useDraft, useEnvironmentDraft } from "./delivery";
import "./conversation.css";
import { ArchiveBack, ArchivedComposer } from "./archive";
import { useThreadConversation } from "./source";

export const ThreadPanel = createContext<
  { open: () => void; preview?: CoreThreadGetResult } | undefined
>(undefined);
export const InitialPrompt = createContext<
  | {
      text: string;
      attachments?: FirstAttachments;
      resources?: FirstResources;
      consumed: () => void;
    }
  | undefined
>(undefined);

type AgentThread = Omit<
  React.ComponentProps<typeof ConversationView>,
  "model"
> & {
  serverId: string;
  unknown: () => void;
};

export function Thread({ agent }: { agent?: AgentThread } = {}) {
  const workspace = useWorkspaceContext();
  const serverId = agent?.serverId ?? workspace.serverId!;
  const id = agent?.thread.id ?? workspace.params.id;
  const { profileId, status } = useConnection(serverId);
  const watch = useWatch(
    threadGet,
    { id },
    { serverId: agent ? "" : serverId },
  );
  const current = agent?.thread ?? watch.data;
  const paused = agent
    ? !!agent.paused || agent.output !== undefined
    : !!watch.stale || status !== "connected" || !current;
  const model = useThreadConversation(
    serverId,
    profileId ?? "",
    id,
    current,
    paused,
    !agent && status === "connected" && !!watch.error && !current,
  );
  const failure = model.delivery?.error;
  const unknown = useEffectEvent(() => agent?.unknown());
  useEffect(() => {
    if (failure && !rejected(failure)) unknown();
  }, [failure]);
  if (agent) return <ConversationView {...agent} model={model} />;
  return <PersonalThread model={model} watch={watch} />;
}

function PersonalThread({
  model,
  watch,
}: {
  model: Model;
  watch: ReadResult<CoreThreadGetResult>;
}) {
  const { serverId, params } = useWorkspaceContext();
  const { profileId, status, apis } = useConnection(serverId!);
  const { data: current, stale, error, isLoading } = watch;
  const paused = !!stale || status !== "connected" || !current;
  const panel = useContext(ThreadPanel);
  const thread =
    (current && model.thread) ??
    (status === "offline" || status === "connecting" || isLoading
      ? (model.thread ??
        (isLoading && panel?.preview?.id === params.id
          ? panel.preview
          : undefined))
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
  const [, saveInitialSelection] = useEnvironmentDraft(serverId!, params.id);
  const preparation = useChatStatus(initial ? "Preparing thread…" : undefined);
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
      if (initial.resources) saveInitialSelection(initial.resources.draft);
      initial.consumed();
    }
  }, [initial, selection, cwd, setDraft, status, stale, saveInitialSelection]);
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
              <Skeleton label="Loading conversation…" rows={3} />
            )}
            {preparation.inline}
          </div>
        </div>
        <ComposerArea meta={preparation.footer || server}>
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
      opening={!current && isLoading && status === "connected" && !stale}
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
  opening,
  thread,
}: {
  server: string;
  opening: boolean;
  selection: ReturnType<typeof useFiles>;
  draft: string;
  setDraft: (text: string) => void;
  serverId: string;
  model: Model;
  paused: boolean;
  thread: CoreThreadGetResult;
}) {
  useSeen(serverId, thread, true);

  const env = useEnvironment({
    serverId,
    threadId: thread.id,
    draftKey: thread.id,
    cwd: thread.cwd,
    harness: thread.harness,
    draft,
    setDraft,
    activity: thread.updated_at,
    disabled: paused || !!model.delivery || !!thread.archived_at,
  });
  const notify = useContext(ThreadNotifications);
  const respond = useMutation(threadRespond, {
    serverId,
    strategy: "confirmed",
  });
  const rpc = useRpcClient(serverId);
  const cancel = useMutation(threadCancel, { serverId, strategy: "pending" });
  return (
    <ConversationView
      env={env}
      thread={thread}
      paused={paused}
      opening={opening}
      server={server}
      selection={selection}
      decisions={{
        respond: async (params) => {
          const result = await respond.mutate(params);
          const decision = thread.permissions
            ?.find((p) => p.PermissionID === params.permission)
            ?.Options?.find((option) => option.id === params.choice)?.decision;
          if (decision === "allow" || decision === "deny")
            notify?.({
              display: "recent",
              type: "info",
              icon: decision === "allow" ? Check : X,
              message:
                decision === "allow"
                  ? "Permission granted"
                  : "Permission denied",
              detail:
                (thread.title || thread.native_title || "Untitled thread") +
                " · " +
                server,
            });
          return result;
        },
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

function turnFailure(status: string, detail?: string) {
  if (status === "rejected") return "The harness rejected this message.";
  if (status === "uncertain")
    return "Delivery status unknown. Check the conversation before sending again.";
  switch (detail) {
    case "model_not_found":
      return "Selected model unavailable. Choose a different model and retry.";
    case "contextWindowExceeded":
      return "Conversation exceeds the model context window. Shorten the input or start a new thread.";
    case "unauthorized":
      return "Provider authorization failed. Check credentials or sign in again.";
    case "usageLimitExceeded":
      return "Provider usage limit reached. Check the quota before retrying.";
    default:
      return "Turn failed. Check model settings and provider access before retrying.";
  }
}

function runningTool(item: ConversationItem | undefined) {
  return (
    item?.Kind === "tool" &&
    "Status" in item &&
    ["inProgress", "in_progress", "running"].includes(item.Status)
  );
}

export const Item = memo(function Item({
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
          {turnFailure(item.Status, item.Detail)}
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
          title={[
            item.Detail || "Tool call",
            runningTool(item) ? "Running" : item.Status,
          ]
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
  progress,
  pending,
}: {
  pending?: { text: string; attachments?: { files: File[] } };
  model: Model;
  title: string;
  paused: boolean;
  batches?: ReturnType<typeof useBatches>;
  requests: React.ReactNode;
  progress: React.ReactNode;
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
  const rowStart = model.older ? 2 : 1;
  function bottom() {
    const el = feed.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
      reading.top = el.scrollTop;
    }
    reading.following = true;
    reading.more = false;
    setMore(false);
  }
  function remember(el: HTMLDivElement) {
    // A queued scroll from bottom() may arrive after the next reflow.
    if (reading.following && el.scrollTop === reading.top) return;
    reading.top = el.scrollTop;
    if (el.scrollHeight - el.scrollTop - el.clientHeight <= 2) {
      reading.following = true;
      reading.more = false;
      return;
    }
    reading.following = false;
    const top = el.getBoundingClientRect().top;
    const children = column.current!.children;
    let index = 0,
      end = ids.length;
    while (index < end) {
      const mid = Math.floor((index + end) / 2);
      if (children[mid + rowStart].getBoundingClientRect().bottom > top)
        end = mid;
      else index = mid + 1;
    }
    reading.anchor = ids[index] ?? "";
    if (reading.anchor)
      reading.offset =
        children[index + rowStart].getBoundingClientRect().top - top;
  }
  function scroll(el: HTMLDivElement) {
    const upward = el.scrollTop < reading.top;
    remember(el);
    if (reading.following) setMore(false);
    else if (upward && el.scrollTop <= 200 && model.older === "ready")
      void model.loadOlder?.();
  }
  // A route change can unmount the feed before queued scroll and toggle events.
  const saveOnLeave = useEffectEvent(() => {
    const el = feed.current;
    const rows = column.current?.children;
    if (!el || !rows) return;
    if (el.clientHeight) remember(el);
    reading.expanded.clear();
    ids.forEach((id, index) => {
      const row = rows[index + rowStart];
      if (row instanceof HTMLDetailsElement && row.open)
        reading.expanded.add(id);
    });
  });
  useLayoutEffect(() => () => saveOnLeave(), [paused]);
  useLayoutEffect(() => {
    if (typeof ResizeObserver === "undefined") return;
    const el = feed.current!;
    const observer = new ResizeObserver(() => {
      if (reading.following) bottom();
    });
    observer.observe(el);
    observer.observe(column.current!);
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
    const anchor =
      index >= 0 ? column.current!.children[index + rowStart] : undefined;
    el.scrollTop = anchor
      ? el.scrollTop +
        anchor.getBoundingClientRect().top -
        el.getBoundingClientRect().top -
        reading.offset
      : reading.top;
    reading.top = el.scrollTop;
    setMore(reading.more);
  }, [
    items,
    batches,
    isLoading,
    notice,
    reading,
    model.older,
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
        onKeyDown={(e) => {
          if (
            (e.key !== "Home" && e.key !== "End") ||
            e.target !== e.currentTarget ||
            e.altKey ||
            e.ctrlKey ||
            e.metaKey ||
            e.shiftKey
          )
            return;
          // A resize can change the distance while a native scroll is in flight.
          e.preventDefault();
          if (e.key === "End") return bottom();
          e.currentTarget.scrollTop = 0;
          scroll(e.currentTarget);
        }}
        onScroll={(e) => scroll(e.currentTarget)}
      >
        <div
          ref={column}
          className="column"
          style={{ overflowWrap: "anywhere" }}
        >
          <h1
            className="thread-title"
            title={title}
            style={{
              fontSize: "var(--tb-text-panel)",
              letterSpacing: "normal",
            }}
          >
            {title}
          </h1>
          {model.older && (
            <Button disabled={!model.loadOlder} onClick={model.loadOlder}>
              {model.older === "waiting"
                ? "Waiting for turn to finish…"
                : model.older === "loading"
                  ? "Loading older messages…"
                  : model.older === "retry"
                    ? "Retry loading older messages"
                    : "Load older messages"}
            </Button>
          )}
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
            !ids.length &&
            ((isLoading && !notice) || model.thread?.status === "starting") && (
              <Skeleton label="Loading conversation…" rows={3} />
            )
          )}
          {requests && (
            <div ref={cards} tabIndex={-1}>
              {requests}
            </div>
          )}
          {progress}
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
  placeholder,
  uploading,
  env,
  paused = false,
  opening = false,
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
  readOnly,
  start,
  output,
}: {
  env?: EnvironmentControls;
  readOnly?: React.ReactNode;
  placeholder?: string;
  uploading?: boolean;
  start?: () => void;
  output?: React.ReactNode;
  thread: CoreThreadGetResult;
  server: string;
  model: Model;
  draft: string;
  setDraft: (text: string) => void;
  selection?: ReturnType<typeof useFiles>;
  paused?: boolean;
  opening?: boolean;
  cancel: () => void;
  cancelling?: boolean;
  cancelError?: Error | null;
  decisions?: DecisionActions;
}) {
  const input = useRef<HTMLTextAreaElement>(null);
  const { delivery, activeTurn, permissions } = model;
  const settings = useContext(ThreadPanel)?.open;
  const selectionLabel = [
    thread.model || "Default model",
    thread.effort || "Default effort",
  ].join(" · ");
  const harness = harnessNames[thread.harness] ?? thread.harness;
  const waiting = permissions.length > 0 || thread.status === "permission";
  const starting = thread.status === "starting";
  const stopping = cancelling || thread.status === "cancelling";
  const stopped =
    thread.status === "ready" &&
    ["interrupted", "cancelled", "canceled"].includes(thread.reason ?? "");
  const files = selection?.files ?? [];
  const fileCount = delivery?.attachments?.files.length ?? files.length;
  const blocked =
    (!!thread.archived_at && !start) ||
    paused ||
    (!start && (starting || model.isLoading || !!model.streamError)) ||
    !!stopping;
  const upload = useUpload(thread, model, selection, blocked, setDraft, paused);
  const batches = useBatches(selection?.api, thread.id, model.items);
  const initial = useContext(InitialPrompt);
  const loadingHistory =
    output === undefined &&
    !model.ids.length &&
    !activeTurn &&
    (opening || model.isLoading);
  const sending = !!delivery && !delivery.error;
  const preparing = !!initial && !delivery;
  let progress: React.ReactNode;
  if (sending) progress = "Sending…";
  else if (preparing) progress = "Preparing thread…";
  else if (stopping) progress = busy("Cancelling…");
  else if (upload.uploading)
    progress = busy(
      `Uploading ${fileCount} ${fileCount === 1 ? "file" : "files"} to ${server}…`,
    );
  else if (loadingHistory) progress = busy("Loading history…");
  else if (!paused && model.sent) progress = model.sent;
  else if (waiting) progress = "Waiting for permission";
  else if (!paused && !model.streamError && !thread.archived_at) {
    if (starting) progress = busy("Starting");
    else if (
      activeTurn ||
      thread.status === "generating" ||
      thread.status === "running"
    ) {
      const last = model.items.get(model.ids.at(-1) ?? "");
      progress = busy(
        last?.Kind === "user"
          ? "Thinking"
          : runningTool(last)
            ? "Running tool"
            : "Generating",
      );
    }
  }
  const status = useChatStatus(progress);
  const started = useRef(false);
  useEffect(() => {
    if (!initial || started.current || model.isLoading) return;
    started.current = true;
    initial.consumed();
    if (initial.resources) {
      const { text } = initial;
      const { expected, draft } = initial.resources;
      const guard = { environment: { expected } };
      function retain() {
        setDraft(text);
        env?.restore(draft);
      }
      if (
        blocked ||
        activeTurn ||
        (initial.attachments && initial.attachments.cwd !== thread.cwd)
      )
        return retain();
      const sent = initial.attachments
        ? upload.send(initial.text, initial.attachments.files, undefined, guard)
        : model.send(initial.text, undefined, undefined, guard);
      void sent.then((ok) => {
        if (!ok) retain();
      });
      return;
    }
    if (initial.attachments) {
      if (!blocked && !activeTurn && initial.attachments.cwd === thread.cwd)
        void upload.send(initial.text, initial.attachments.files);
    } else if (blocked) setDraft(initial.text);
    else void model.send(initial.text);
  }, [initial, model, setDraft, upload, blocked, activeTurn, thread.cwd, env]);
  const [applying, setApplying] = useState(false);
  const content = draft.trim() || files.length || selection?.missing;
  const canSend =
    !delivery &&
    !applying &&
    !env?.blocked &&
    !initial &&
    !blocked &&
    !upload.uploading &&
    !selection?.blocked &&
    !!content;
  function submit() {
    if (!canSend) return;
    if (start) return start();
    function send(environment?: CoreThreadSendParams["environment"]) {
      if (environment || env?.hasSelection) {
        setApplying(true);
        const resources = { environment };
        const sent = files.length
          ? upload.send(draft, files, undefined, resources)
          : model.send(draft, undefined, activeTurn, resources);
        void sent.then((ok) => {
          setApplying(false);
          if (ok) {
            if (!files.length) setDraft("");
            env?.clear();
          }
        });
      } else if (files.length) void upload.send(draft, files);
      else {
        void model.send(draft, undefined, activeTurn);
        setDraft("");
      }
      input.current?.focus();
    }
    if (env) env.prepare(send);
    else send();
  }
  const differentProject =
    !!delivery?.attachments && delivery.attachments.cwd !== thread.cwd;
  function retry() {
    if (!delivery || delivery.resources || differentProject) return;
    if (delivery.attachments)
      void upload.send(delivery.text, delivery.attachments.files, delivery);
    else void model.send(delivery.text, undefined, activeTurn);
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
  const title = thread.title || thread.native_title || "Untitled thread";
  const feed =
    output !== undefined ? (
      output
    ) : (
      <Feed
        paused={paused}
        batches={batches}
        progress={status.inline}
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
        title={title}
      />
    );
  if (readOnly)
    return (
      <Session>
        {feed}
        <div className="agent-return">{readOnly}</div>
      </Session>
    );
  if (thread.archived_at && !start)
    return (
      <Session>
        <ArchiveBack />
        {feed}
        <ComposerArea meta={server + " · " + thread.cwd}>
          <ArchivedComposer title={title} />
        </ComposerArea>
      </Session>
    );
  return (
    <Session>
      {feed}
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
            {progress ? (
              status.footer
            ) : delivery?.error && !activeTurn ? null : (
              <Activity
                state={
                  paused && !opening
                    ? "stale"
                    : stopped
                      ? "Turn stopped · Ready"
                      : thread.status
                }
              />
            )}
          </>
        }
      >
        {!paused && model.streamError && (
          <ValidationMessage>{model.streamError}</ValidationMessage>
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
                delivery.resources
                  ? "Could not confirm delivery. " +
                    delivery.error.message +
                    " Check the conversation before sending again."
                  : rejected(delivery.error)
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
              {!start &&
                !delivery.resources &&
                rejected(delivery.error) &&
                !differentProject && (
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
              {!delivery.resources && (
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
              )}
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
              Retry upload and send
            </Button>
          </div>
        )}
        <Composer
          disabled={
            (upload.uploading && !upload.interrupted) ||
            !!initial ||
            applying ||
            !!(delivery?.resources && sending)
          }
          attachments={
            selection && {
              ...selection,
              locked: upload.uploading || uploading,
              change: upload.change,
            }
          }
          label="Message"
          value={draft}
          change={env?.change ?? setDraft}
          completion={env?.completion}
          submit={submit}
          inputRef={input}
          placeholder={
            placeholder ??
            (thread.status !== "new" ||
            model.ids.length ||
            delivery ||
            initial ||
            loadingHistory
              ? "Ask a follow-up"
              : "Send your first message")
          }
        >
          <div className="thread-choice">
            <HarnessMark name={harness} />
            <strong>{harness}</strong>
            <Button
              className="thread-model"
              aria-label={"Model and effort: " + selectionLabel}
              title={selectionLabel}
              aria-haspopup="dialog"
              disabled={!settings || paused}
              onClick={settings}
            >
              <span>
                <bdi>{thread.model || "Default model"}</bdi>
              </span>
              <span>· {thread.effort || "Default effort"}</span>
              <ChevronDown />
            </Button>
          </div>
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
        {env && (
          <fieldset
            className="env-lock"
            disabled={upload.uploading || !!initial || applying}
          >
            {env.panel}
          </fieldset>
        )}
      </ComposerArea>
    </Session>
  );
}
