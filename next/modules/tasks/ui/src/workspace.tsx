import { useMemo, useEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Button, Disclosure, ListItem } from "@tariboy/design-system";
import { RpcError } from "@tariboy/client";
import {
  diagnosticFields,
  useQuery,
  useWatch,
  useRpcClient,
} from "@tariboy/ui-sdk";
import {
  createTasksClient,
  type SchemaTasksItemsTask as Row,
} from "@tariboy/tasks-client";
import {
  Ellipsis,
  Layers,
  ListFilter,
  Plus,
  Settings2,
  X,
  RefreshCw,
} from "lucide-react";
import {
  agentsList,
  changeGrants,
  discussion,
  queueList,
  statusCode,
  statusLabel,
  taskList,
} from "./api";
import { useRevision, useSnapshot, useHidden, useLatestChange } from "./live";
import { Status, type Task } from "./data";
import { Detail } from "./detail";
import { Ledger } from "./layouts";
import { Conversation } from "./conversation";
import { Editor, type Values } from "./editor";
import { Management, type ManagementMode, type Change } from "./management";
import {
  all,
  closed,
  FilterForm,
  type Filters,
  Notice,
  statuses,
  StatusField,
} from "./states";
import "./tokens.css";
import "./demo.css";
import "./workspace.css";

type Modal = ManagementMode | "new" | "subtask" | "edit" | "filters";
type Props = {
  server: string;
  serverId: string;
  online: boolean;
  sidebar: HTMLElement | null;
  picker: ReactNode;
};
function matches(t: Task, f: Filters) {
  return (
    (!f.status || t.status === f.status) &&
    (!f.waitingFor || t.waiting_for?.includes(f.waitingFor)) &&
    (!f.parent || t.parent === f.parent) &&
    (!f.assignee || (t.assignee || "@none") === f.assignee)
  );
}

export function Workspace({
  serverId,
  server,
  online,
  sidebar,
  picker,
}: Props) {
  const rpc = useRpcClient(serverId);
  const api = createTasksClient(rpc).items;
  const {
    reload,
    refresh,
    retry,
    restart,
    ready,
    error: watchError,
  } = useRevision(serverId, online);
  const queues = useQuery(queueList, { reload }, { serverId });
  const items = useQuery(taskList, { reload }, { serverId });
  const people = useWatch(agentsList, { retry }, { serverId });
  const agents = (people.data ?? []).map((a) => a.name);
  const queueData = useSnapshot(serverId, queues, online);
  const taskData = useSnapshot(serverId, items, online);
  const rows = useMemo(
    () =>
      (taskData ?? []).map((t) => ({
        ...t,
        status: statusLabel(t.status),
      })),
    [taskData],
  );
  const owners: Record<string, string[]> = Object.fromEntries(
    (queueData ?? []).map((q) => [q.prefix, q.owners ?? []]),
  );
  const replyModes: Record<string, string> = Object.fromEntries(
    (queueData ?? []).map((q) => [q.prefix, q.reply_mode]),
  );
  const [prefix, setQueue] = useState("");
  const queue = Object.hasOwn(owners, prefix)
    ? prefix
    : (queueData?.[0]?.prefix ?? "");
  if (!prefix && queue) setQueue(queue);
  const [filter, setFilter] = useState(all);
  const [choice, choose] = useState("");
  const [limit, setLimit] = useState(100);
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [message, notify] = useState("");
  const [error, warn] = useState("");
  const [wide, setWide] = useState(false);
  const [pending, setPending] = useState(false);
  const writing = useRef(false);
  const requests = useRef(new Map<string, { body: string; id: string }>());
  function requestId(key: string, body: string) {
    const previous = requests.current.get(key);
    if (previous?.body === body) return previous.id;
    const id = crypto.randomUUID();
    requests.current.set(key, { body, id });
    return id;
  }
  const [dialog, show] = useState<{
    mode: Modal;
    queue: string;
    task?: Row;
    owners: typeof owners;
    replyModes: typeof replyModes;
  }>();
  const modal = dialog?.mode;
  const main = useRef<HTMLDivElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  const menu = useRef<HTMLDivElement>(null);
  const history = useRef<{ filter: Filters; key: string }[]>([]);
  useEffect(() => {
    const observer = new ResizeObserver(([entry]) =>
      setWide(entry.contentRect.width >= 700),
    );
    observer.observe(main.current!);
    return () => observer.disconnect();
  }, []);
  const group = useMemo(
    () => rows.filter((t) => t.queue === queue),
    [rows, queue],
  );
  const filtered = group.filter((t) => matches(t, filter));
  const index = filtered.findIndex((t) => t.key === choice);
  const list = filtered.slice(0, Math.max(limit, index + 1));
  const selected = choice
    ? rows.find((t) => t.key === choice)
    : wide
      ? list[0]
      : undefined;
  const outside =
    selected && index < 0 && choice
      ? selected.queue !== queue
        ? selected.key + " moved to " + selected.queue + "."
        : selected.key + " no longer matches these filters."
      : "";
  if (wide && !choice && selected) choose(selected.key);
  const key = selected?.key ?? "";
  const comments = useQuery(discussion, { key, reload }, { serverId });
  const entries = useSnapshot(key, comments, online);
  const readError =
    items.error ?? queues.error ?? people.error ?? watchError ?? comments.error;
  const syncing =
    !ready ||
    !items.data ||
    !queues.data ||
    people.data === undefined ||
    !!(items.stale || queues.stale || people.stale || readError) ||
    (!!key && (!comments.data || !!comments.stale));
  const hidden = useHidden(
    online,
    !syncing,
    items.error,
    queues.error,
    watchError,
    comments.error,
  );
  useEffect(() => {
    if (!hidden) return;
    show(undefined);
    setDrafts({});
    choose("");
    setFilter(all);
    setQueue("");
    warn("");
    notify("");
    history.current = [];
    requests.current.clear();
  }, [hidden]);
  const latest = useLatestChange(
    hidden ? undefined : { queue, group, selected: key, notes: entries ?? [] },
    !syncing,
    online,
  );
  const update =
    latest && group.some((row) => row.key === latest.key) ? latest : undefined;
  const connection = !online ? "Offline" : syncing ? "Syncing" : "Live";

  const locked = syncing || pending;
  function retryReads() {
    refresh();
    if (watchError || people.error) restart();
  }
  const state =
    !taskData || !queueData
      ? readError
        ? "failed"
        : "loading"
      : outside
        ? undefined
        : !queue
          ? "noQueues"
          : !group.length
            ? "empty"
            : !list.length
              ? "filtered"
              : undefined;
  const active = [
    filter.status,
    filter.assignee,
    filter.waitingFor && "Waiting for @" + filter.waitingFor,
    filter.parent,
  ].filter(Boolean);
  function focus(selector: string) {
    const origin = document.activeElement;
    requestAnimationFrame(() => {
      const current = document.activeElement;
      if (current !== origin && current?.closest(".ledger-detail")) return;
      main.current?.querySelector<HTMLElement>(selector)?.focus();
    });
  }
  function launch(mode: Modal) {
    previous.current = (
      menu.current?.matches(":popover-open")
        ? main.current?.querySelector(".task-actions")
        : document.activeElement
    ) as HTMLElement;
    menu.current?.hidePopover?.();
    warn("");
    notify("");
    requests.current.delete("create");
    show({
      mode,
      queue:
        mode === "new" || mode === "queues"
          ? queue
          : (selected?.queue ?? queue),
      owners,
      replyModes,
      task:
        mode === "queues" || mode === "new" || mode === "filters"
          ? undefined
          : selected,
    });
  }
  function close() {
    if (writing.current) return;
    show(undefined);
    warn("");
    requestAnimationFrame(() => {
      if (previous.current?.isConnected) previous.current.focus();
      else focus(".task-top button");
    });
  }
  function reset(next = queue, f = all, key = "") {
    history.current = [];
    setFilter(f);
    setQueue(next);
    setLimit(100);
    choose(key);
    notify("");
    warn("");
  }
  function open(key: string) {
    const target = rows.find((t) => t.key === key);
    if (!target) {
      warn("Task unavailable. Refresh the queue.");
      return;
    }
    if (target.queue !== queue) setQueue(target.queue);
    const last = history.current.at(-1);
    if (last?.key === key) {
      setFilter(last.filter);
      history.current.pop();
    } else if (!matches(target, filter)) {
      history.current.push({ filter, key: selected?.key ?? "" });
      setFilter(all);
    }
    choose(key);
    notify("");
    warn("");
    focus(
      selected?.parent === key
        ? '[data-child="' + selected.key + '"]'
        : ".task-detail h2",
    );
  }
  function back() {
    const origin = history.current[0];
    const next = origin?.filter ?? filter;
    const visible = group.filter((row) => matches(row, next));
    const index = visible.findIndex(
      (row) => row.key === (origin?.key ?? selected?.key),
    );
    reset(queue, next);
    setLimit(Math.max(limit, index + 1));
    focus(
      visible.length
        ? '[data-task="' + visible[Math.max(0, index)].key + '"]'
        : ".task-filter",
    );
  }
  async function write<T>(
    action: () => Promise<T>,
    success: (result: T) => void,
    conflict?: string,
  ) {
    if (locked || writing.current) return;
    writing.current = true;
    setPending(true);
    warn("");
    notify("");
    try {
      const result = await action();
      success(result);
      return result;
    } catch (e) {
      if (
        conflict &&
        e instanceof RpcError &&
        diagnosticFields(e.data).Code === "tasks.conflict"
      ) {
        warn(conflict);
        return;
      }
      if (modal === "queues" || modal === "access") {
        show(undefined);
        warn(
          "Some changes may have been saved. Reopen the panel to review current settings. " +
            (e instanceof Error ? e.message : ""),
        );
        return;
      }
      warn(
        "Change not confirmed. Check the latest data before retrying. " +
          (e instanceof Error ? e.message : ""),
      );
    } finally {
      writing.current = false;
      setPending(false);
      refresh();
    }
  }
  function saved(row: Row) {
    reset(
      row.queue,
      matches({ ...row, status: statusLabel(row.status) }, filter)
        ? filter
        : all,
      row.key,
    );
    show(undefined);
    notify(
      row.key +
        (modal === "new" || modal === "subtask" ? " created." : " updated."),
    );
    focus(".task-detail h2");
  }
  const original = dialog?.task;
  const current = original && rows.find((t) => t.key === original.key);
  const missing =
    (original && (!current || current.queue !== original.queue)) ||
    (dialog?.queue && !Object.hasOwn(owners, dialog.queue));
  const modalError = missing
    ? "This task was moved or is no longer available. Close and refresh."
    : error;
  function save({ assignee, ...values }: Values) {
    if (modal === "edit" && current) {
      void write(
        () =>
          api.update({ ...values, key: current.key, version: current.version }),
        saved,
      );
    } else if (modal === "new" || modal === "subtask") {
      void write(() => {
        const input = {
          ...values,
          queue: dialog!.queue,
          assignee,
          parent: original?.key,
        };
        const body = JSON.stringify({
          ...input,
          importance: String(input.importance),
        });
        return api.create({ ...input, request_id: requestId("create", body) });
      }, saved);
    }
  }
  async function manage(change: Change) {
    if (change.rows && original) {
      const target = change.rows.find((t) => t.key === original.key)!;
      await api.move({
        key: original.key,
        version: original.version,
        queue: target.queue,
        parent: target.parent ?? "",
      });
    } else if (change.owners && change.queue) {
      const prefix = change.queue;
      const before = dialog!.owners[prefix];
      if (JSON.stringify(before) !== JSON.stringify(owners[prefix]))
        throw Error("Queue ownership changed.");
      const initialMode = dialog!.replyModes[prefix];
      if (change.replyMode && initialMode !== replyModes[prefix])
        throw Error("Reply automation changed.");
      if (!before) await api.queueCreate({ queue: prefix });
      if (change.replyMode && change.replyMode !== (initialMode ?? "semi"))
        await api.queueMode({ queue: prefix, reply_mode: change.replyMode });
      await changeGrants(
        before ?? [],
        change.owners[prefix],
        (operation, agent) => api.owners({ queue: prefix, operation, agent }),
      );
    } else if (change.access && original) {
      if (JSON.stringify(original.access) !== JSON.stringify(current?.access))
        throw Error("Branch access changed.");
      await changeGrants(
        original.access ?? [],
        change.access[original.key],
        (operation, agent) =>
          api.access({ key: original.key, operation, agent }),
      );
    }
  }
  if (hidden) {
    return (
      <div className="task-main" ref={main}>
        <Notice
          server={server}
          state="failed"
          disabled={!online}
          act={() => {
            refresh();
            restart();
          }}
        />
      </div>
    );
  }
  const rail = queue && (
    <>
      <Disclosure title="Queues" open>
        {Object.keys(owners).map((q) => (
          <ListItem key={q} active={q === queue} onClick={() => reset(q)}>
            <Layers aria-hidden />
            <span className="queue-name">{q}</span>
          </ListItem>
        ))}
      </Disclosure>
      <Disclosure title="Status" open>
        {statuses.map((s) => (
          <ListItem
            key={s}
            active={filter.status === s}
            onClick={() =>
              reset(queue, { ...filter, status: filter.status === s ? "" : s })
            }
          >
            <Status status={s} />
            <span className="task-count">
              {group.filter((t) => t.status === s).length}
            </span>
          </ListItem>
        ))}
      </Disclosure>
      <ListItem onClick={() => launch("queues")}>
        <Settings2 aria-hidden /> Manage queues
      </ListItem>
    </>
  );
  const detail = selected && (
    <Detail
      task={selected}
      position={
        outside
          ? undefined
          : `#${list.indexOf(selected) + 1} of ${filtered.length}`
      }
      agents={agents}
      disabled={locked}
      message=""
      dismiss={(name) =>
        void write(
          () =>
            api.dismiss({
              key: selected.key,
              version: selected.version,
              waiting_for: name,
            }),
          () => notify(`Dismissed request for @${name} on ${selected.key}.`),
          "Task changed. Review the latest requests before dismissing.",
        )
      }
      open={open}
      assign={(agent) =>
        void write(
          () =>
            api.assign({ key: selected.key, version: selected.version, agent }),
          saved,
        )
      }
      controls={
        <StatusField
          task={selected}
          rows={rows}
          disabled={locked}
          change={(s) =>
            void write(
              () =>
                api.update({
                  key: selected.key,
                  version: selected.version,
                  status: statusCode(s),
                }),
              saved,
            )
          }
        />
      }
      actions={
        <>
          <Button
            className="task-actions"
            aria-label="Task actions"
            disabled={locked}
            popoverTarget="task-commands"
          >
            <Ellipsis aria-hidden />
          </Button>
          <div id="task-commands" popover="auto" ref={menu}>
            <Button onClick={() => launch("edit")}>Edit task</Button>
            <Button onClick={() => launch("move")}>Move branch</Button>
            <Button onClick={() => launch("access")}>Branch access</Button>
          </div>
        </>
      }
      add={
        !closed(selected) && (
          <Button disabled={locked} onClick={() => launch("subtask")}>
            <Plus aria-hidden /> Add subtask
          </Button>
        )
      }
      thread={
        <Conversation
          key={selected.key}
          loaded={!!entries}
          notes={(entries ?? []).map(({ id, author, created, text }) => ({
            id,
            author,
            time: new Date(created).toLocaleTimeString([], {
              hour: "2-digit",
              minute: "2-digit",
            }),
            created,
            text,
          }))}
          taskKey={selected.key}
          agents={agents}
          draft={drafts[selected.key] ?? ""}
          setDraft={(text) =>
            setDrafts((d) =>
              // A previous composer may finish posting after this task was reopened.
              !text && d[selected.key] !== drafts[selected.key]
                ? d
                : { ...d, [selected.key]: text },
            )
          }
          disabled={locked}
          post={async (text) => {
            const note = await write(
              () =>
                api.comment({
                  key: selected.key,
                  text,
                  request_id: requestId(selected.key, text),
                }),
              () => {
                requests.current.delete(selected.key);
              },
            );
            return note ? (note.unresolved ?? []) : undefined;
          }}
        />
      }
    >
      {rows.filter((t) => t.parent === selected.key)}
    </Detail>
  );
  return (
    <div className="task-main" ref={main}>
      {sidebar && createPortal(rail, sidebar)}
      <div className="task-top" data-detail={!!selected}>
        <div className="ledger-heading">
          <h1>
            {queue ? (
              <>
                {queue} <span>queue</span>
              </>
            ) : (
              "Tasks"
            )}
          </h1>
          {queue && (
            <div className="ledger-counts">
              {group.length} {group.length === 1 ? "task" : "tasks"} ·{" "}
              {group.filter((t) => t.status.startsWith("Waiting")).length}{" "}
              waiting · {group.filter((t) => t.status === "Done").length} done
            </div>
          )}
        </div>
        <div className="ledger-live" data-state={connection}>
          <strong>{connection}</strong>
          <span role="status">
            {!online
              ? "Showing last known data. You can still draft a comment."
              : update && (
                  <span key={update.announcementId}>{update.summary}</span>
                )}
          </span>
        </div>
        {picker}
        <Button
          aria-label="Refresh tasks"
          title="Refresh tasks"
          disabled={pending || !online}
          onClick={() => {
            retryReads();
            warn("");
            notify("");
          }}
        >
          <RefreshCw aria-hidden />
        </Button>
        {queue && (
          <>
            <Button
              variant="outlined"
              className="task-filter"
              onClick={() => launch("filters")}
            >
              <ListFilter aria-hidden /> Filters
              {active.length ? " (" + active.length + ")" : ""}
            </Button>
            <Button
              variant="action"
              disabled={locked}
              onClick={() => launch("new")}
            >
              <Plus aria-hidden /> New task
            </Button>
          </>
        )}
      </div>
      {online && readError && !modal && (
        <div className="ledger-notice" role="alert">
          Couldn’t sync tasks.
          <Button onClick={retryReads}>Retry</Button>
        </div>
      )}
      {outside && selected && (
        <div className="ledger-filtered">
          <span>{outside}</span>
          <Button onClick={() => reset(selected.queue, all, selected.key)}>
            Show in queue
          </Button>
        </div>
      )}
      {!!active.length && (
        <div className="ledger-filtered">
          <span>
            {active.map((a) => (a === "@none" ? "Unassigned" : a)).join(" · ")}
          </span>
          <Button
            aria-label="Remove filters"
            onClick={() => {
              reset();
              focus(".task-filter");
            }}
          >
            <X aria-hidden />
          </Button>
        </div>
      )}
      {(message || (error && !modal)) && (
        <div
          className={"ledger-notice" + (error ? "" : " success")}
          role={error ? "alert" : "status"}
        >
          {error || message}
          <Button
            aria-label="Dismiss"
            onClick={() => {
              notify("");
              warn("");
              focus(selected ? ".task-detail h2" : ".task-filter");
            }}
          >
            <X aria-hidden />
          </Button>
        </div>
      )}
      {state ? (
        <Notice
          server={server}
          state={state}
          disabled={
            state === "failed" ? !online : state === "filtered" ? false : locked
          }
          act={() => {
            if (state === "noQueues") launch("queues");
            else if (state === "empty") launch("new");
            else if (state === "failed") {
              refresh();
              restart();
            } else reset();
          }}
        />
      ) : (
        <Ledger
          tasks={list}
          update={update}
          detailed
          selected={selected}
          open={open}
          close={back}
          detail={detail}
          footer={
            list.length < filtered.length && (
              <Button
                className="ledger-more"
                onClick={() => {
                  setLimit(list.length + 100);
                  focus('[data-task="' + filtered[list.length].key + '"]');
                }}
              >
                Load more tasks
              </Button>
            )
          }
        />
      )}
      {modal === "filters" ? (
        <FilterForm
          agents={agents}
          filter={filter}
          rows={group}
          close={close}
          apply={(next) => {
            reset(queue, next);
            close();
          }}
        />
      ) : modal === "new" || modal === "edit" || modal === "subtask" ? (
        <Editor
          server={server}
          agents={agents}
          saving={pending}
          retry={online && readError ? retryReads : undefined}
          queue={dialog!.queue}
          task={modal === "edit" ? original : undefined}
          parent={modal === "subtask" ? original : undefined}
          conflict={
            modal === "edit" && current?.version !== original?.version
              ? current
              : undefined
          }
          close={close}
          disabled={locked || !!missing}
          error={modalError}
          save={save}
        />
      ) : (
        modal &&
        dialog && (
          <Management
            mode={modal}
            agents={agents}
            rows={rows}
            task={original}
            queue={dialog.queue}
            owners={dialog.owners}
            replyModes={dialog.replyModes}
            access={original ? { [original.key]: original.access ?? [] } : {}}
            close={close}
            disabled={locked || !!missing}
            error={modalError}
            save={(change) =>
              void write(
                () => manage(change),
                () => {
                  show(undefined);
                  if (change.queue) reset(change.queue, all, change.key);
                  notify(change.message);
                  focus(change.key ? ".task-detail h2" : ".task-top button");
                },
              )
            }
          />
        )
      )}
    </div>
  );
}
