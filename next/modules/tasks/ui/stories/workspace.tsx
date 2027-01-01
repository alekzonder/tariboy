import { useEffect, useRef, useState } from "react";
import {
  Button,
  Disclosure,
  ListItem,
  WorkspaceShell,
} from "@tariboy/design-system";
import {
  Ellipsis,
  Layers,
  ListChecks,
  ListFilter,
  Plus,
  Server,
  Settings2,
  X,
} from "lucide-react";
import { discussion, rank, Status, tasks, type Task } from "./data";
import { Detail } from "./detail";
import { Layout } from "./layouts";
import { Conversation, type Note } from "./conversation";
import { Editor } from "./editor";
import { Management, type ManagementMode } from "./management";
import {
  all,
  closed,
  FilterForm,
  type Filters,
  Notice,
  notices,
  statuses,
  StatusField,
} from "./states";
import "./tokens.css";
import "./demo.css";
import "./workspace.css";

type Modal = ManagementMode | "new" | "subtask" | "edit" | "filters";
export type Start =
  | Modal
  | keyof typeof notices
  | "validation"
  | "saving"
  | "entry"
  | "queue"
  | "detail"
  | "assign"
  | "offline"
  | "conflict"
  | "long"
  | "more"
  | "review"
  | "reopen"
  | "mention"
  | "uncertain"
  | "comment";
const modals: Modal[] = [
  "new",
  "subtask",
  "edit",
  "filters",
  "move",
  "queues",
  "access",
];
const initialNotes = discussion.map(([author, time, text]) => ({
  author,
  time,
  text,
}));
function initialRows(start: Start) {
  if (start === "noQueues") return [];
  return tasks.map((t) => {
    if (start === "long" && t.key === "DEV-42")
      return {
        ...t,
        title:
          "Verify reconnect recovery with two clients after a delayed acknowledgement on the staging server",
        description:
          "Inspect the request trace before replaying the queued operation.\n" +
          "trace_4f79".repeat(12),
      };
    if (start === "reopen" || start === "review") {
      if (t.parent === "DEV-42" || (t.key === "DEV-42" && start === "reopen"))
        return { ...t, status: "Done" };
    }
    return t;
  });
}
function matches(t: Task, f: Filters) {
  return (
    (!f.status || t.status === f.status) &&
    (!f.parent || t.parent === f.parent) &&
    (!f.assignee || (t.assignee || "none") === f.assignee)
  );
}

export function Workspace({ start = "queue" }: { start?: Start }) {
  const [rows, setRows] = useState<Task[]>(() => initialRows(start));
  const [owners, setOwners] = useState<Record<string, string[]>>(() =>
    start === "noQueues"
      ? {}
      : {
          DEV: ["mira"],
          OPS: ["ben"],
          ...(start === "empty" ? { QA: [] } : {}),
        },
  );
  const [queue, setQueue] = useState(
    start === "empty"
      ? "QA"
      : start === "noQueues"
        ? ""
        : start === "filtered"
          ? "OPS"
          : "DEV",
  );
  const [access, setAccess] = useState<Record<string, string[]>>({});
  const [notes, setNotes] = useState<Record<string, Note[]>>({
    "DEV-42": initialNotes,
  });
  const [drafts, setDrafts] = useState<Record<string, string>>({
    "DEV-42":
      start === "mention"
        ? "@alice Can you check the retry trace before we close this?"
        : "",
  });
  const [filter, setFilter] = useState<Filters>(
    start === "filtered" ? { ...all, status: "Waiting" } : all,
  );
  const [entry, setEntry] = useState(start === "entry");
  const [more, setMore] = useState(start === "more");
  const [modal, show] = useState<Modal | undefined>(
    start === "validation" || start === "saving"
      ? "new"
      : start === "conflict"
        ? "edit"
        : modals.find((m) => m === start),
  );
  const [editorState, setEditorState] = useState(
    start === "validation" || start === "saving" ? start : undefined,
  );
  const [conflict, setConflict] = useState(start === "conflict");
  const [offline, setOffline] = useState(
    start === "offline" || start === "uncertain",
  );
  const [notice, setNotice] = useState<keyof typeof notices | undefined>(
    start in notices && !["noQueues", "empty", "filtered"].includes(start)
      ? (start as keyof typeof notices)
      : undefined,
  );
  const [choice, choose] = useState(
    [
      "entry",
      "queue",
      "more",
      "empty",
      "filtered",
      "noQueues",
      "new",
      "filters",
      "queues",
    ].includes(start)
      ? ""
      : start === "assign"
        ? "DEV-43"
        : start === "reopen"
          ? "DEV-45"
          : "DEV-42",
  );
  const [message, notify] = useState("");
  const [wide, setWide] = useState(false);
  const main = useRef<HTMLDivElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  const menu = useRef<HTMLDivElement>(null);
  const history = useRef<{ filter: Filters; key: string }[]>([]);
  useEffect(() => {
    if (entry || !main.current || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) =>
      setWide(entry.contentRect.width >= 900),
    );
    observer.observe(main.current);
    return () => observer.disconnect();
  }, [entry]);
  useEffect(() => {
    if (start !== "comment" && start !== "mention") return;
    const detail = main.current?.querySelector(".ledger-detail");
    if (detail)
      document.fonts.ready.then(() =>
        requestAnimationFrame(() => (detail.scrollTop = detail.scrollHeight)),
      );
  }, [start]);
  const sorted = [...rows].sort(rank);
  const group = sorted.filter((t) => t.queue === queue);
  const filtered = group.filter((t) => matches(t, filter));
  const list = more ? filtered.slice(0, 5) : filtered;
  const selected =
    list.find((t) => t.key === choice) ?? (wide ? list[0] : undefined);
  const state =
    notice ??
    (!queue
      ? "noQueues"
      : !group.length
        ? "empty"
        : !list.length
          ? "filtered"
          : undefined);
  const active = Object.values(filter).filter(Boolean);
  function focus(selector: string) {
    requestAnimationFrame(() =>
      main.current?.querySelector<HTMLElement>(selector)?.focus(),
    );
  }
  function launch(mode: Modal) {
    const trigger = menu.current?.matches(":popover-open")
      ? main.current?.querySelector<HTMLElement>(".task-actions")
      : document.activeElement;
    previous.current = trigger as HTMLElement;
    menu.current?.hidePopover?.();
    setEditorState(undefined);
    show(mode);
  }
  function close() {
    show(undefined);
    requestAnimationFrame(() => {
      if (previous.current?.isConnected) previous.current.focus();
      else focus(".task-top button");
    });
  }
  function reset(next = queue, f = all, key = "") {
    setNotice(undefined);
    history.current = [];
    setFilter(f);
    setQueue(next);
    setMore(false);
    choose(key);
    notify("");
  }
  function open(key: string) {
    const target = rows.find((t) => t.key === key)!;
    const last = history.current.at(-1);
    if (last?.key === key) {
      setFilter(last.filter);
      history.current.pop();
    } else if (!matches(target, filter)) {
      history.current.push({ filter, key: selected?.key ?? "" });
      setFilter(all);
    }
    if (!list.includes(target)) setMore(false);
    choose(key);
    notify("");
    focus(
      selected?.parent === key
        ? '[data-child="' + selected.key + '"]'
        : ".task-detail h2",
    );
  }
  function back() {
    const origin = history.current[0];
    reset(queue, origin?.filter ?? filter);
    focus('[data-task="' + (origin?.key ?? selected?.key) + '"]');
  }
  function update(changes: Partial<Task>, message: string) {
    if (!selected) return;
    const next = { ...selected, ...changes };
    setRows(rows.map((t) => (t === selected ? next : t)));
    if (!matches(next, filter)) setFilter(all);
    setMore(false);
    choose(next.key);
    notify(message);
  }
  const locked = offline || !!notice;
  if (entry)
    return (
      <div className="tasks-demo work-ledger">
        <WorkspaceShell
          title="Tasks"
          sidebar={
            <ListItem active onClick={() => setEntry(false)}>
              <ListChecks aria-hidden />
              Tasks
            </ListItem>
          }
          action={<span className="task-source">Demo data</span>}
        >
          <div className="task-main">
            <div className="task-empty task-entry">
              <h1>Open Tasks</h1>
              <p>Choose the server that owns your queues.</p>
              <Button variant="outlined" onClick={() => setEntry(false)}>
                <Server aria-hidden /> Studio A <span>Open tasks</span>
              </Button>
              <Button disabled variant="outlined">
                <Server aria-hidden /> Staging <span>Offline</span>
              </Button>
              <p>Reconnect Staging in Settings to use its queues.</p>
            </div>
          </div>
        </WorkspaceShell>
      </div>
    );
  const sidebar = (
    <>
      <ListItem active onClick={() => reset()}>
        <ListChecks aria-hidden />
        Tasks
      </ListItem>
      {queue && !notice && (
        <>
          {" "}
          <Disclosure title="Queues" open>
            {Object.keys(owners).map((q) => (
              <ListItem key={q} active={q === queue} onClick={() => reset(q)}>
                <Layers aria-hidden />
                <span className="queue-name">{q}</span>
              </ListItem>
            ))}
          </Disclosure>
          {queue && (
            <Disclosure title="Status" open>
              {statuses.map((s) => (
                <ListItem
                  key={s}
                  active={filter.status === s}
                  onClick={() =>
                    reset(queue, {
                      ...filter,
                      status: filter.status === s ? "" : s,
                    })
                  }
                >
                  <Status status={s} />
                  {!more && !notice && (
                    <span className="task-count">
                      {group.filter((t) => t.status === s).length}
                    </span>
                  )}
                </ListItem>
              ))}
            </Disclosure>
          )}
        </>
      )}
      {!locked && queue && (
        <Disclosure title="Manage" open>
          <ListItem onClick={() => launch("queues")}>
            <Settings2 aria-hidden />
            Manage queues
          </ListItem>
        </Disclosure>
      )}
    </>
  );
  return (
    <div className="tasks-demo work-ledger">
      <WorkspaceShell
        title="Tasks"
        sidebar={sidebar}
        action={
          <span className="task-source">
            <Server aria-hidden />
            Studio A · Demo data
          </span>
        }
      >
        <div className="task-main" ref={main}>
          <div className="task-top">
            <h1>
              {queue ? (
                <>
                  {queue} <span>queue</span>
                </>
              ) : (
                "Tasks"
              )}
            </h1>
            {queue && !notice && (
              <>
                <Button
                  variant="outlined"
                  className="task-filter"
                  onClick={() => launch("filters")}
                >
                  <ListFilter aria-hidden />
                  Filters{active.length ? " (" + active.length + ")" : ""}
                </Button>
                <Button
                  variant="action"
                  disabled={locked}
                  onClick={() => launch("new")}
                >
                  <Plus aria-hidden />
                  New task
                </Button>
              </>
            )}
          </div>
          {offline && (
            <div className="ledger-notice" role="alert">
              {start === "uncertain"
                ? "Save not confirmed. Check the latest version before trying again."
                : "Studio A is offline. Showing saved tasks."}
              <Button
                onClick={() => {
                  setOffline(false);
                  focus(".success button");
                  notify(
                    start === "uncertain"
                      ? "Your change was not saved. Studio A is back online."
                      : "Tasks refreshed.",
                  );
                }}
              >
                Reconnect
              </Button>
            </div>
          )}
          {!!active.length && !notice && (
            <div className="ledger-filtered">
              <span>
                {active
                  .map((a) => (a === "none" ? "Unassigned" : a))
                  .join(" · ")}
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
          {message && (
            <div
              className="ledger-notice success"
              data-warning={message.startsWith("Your change was not saved")}
              role="status"
            >
              {message}
              <Button
                aria-label="Dismiss"
                onClick={() => {
                  notify("");
                  focus(selected ? ".task-detail h2" : ".task-filter");
                }}
              >
                <X aria-hidden />
              </Button>
            </div>
          )}
          {state ? (
            <Notice
              state={state}
              act={() => {
                if (state === "noQueues") launch("queues");
                else if (state === "empty") launch("new");
                else {
                  reset();
                  focus(".task-filter");
                }
              }}
            />
          ) : (
            <Layout
              detailed
              concept="A"
              tasks={list}
              returning={false}
              selected={selected}
              open={open}
              close={back}
              footer={
                more && (
                  <Button
                    className="ledger-more"
                    onClick={() => {
                      setMore(false);
                      focus('[data-task="' + filtered[5].key + '"]');
                    }}
                  >
                    Load more tasks
                  </Button>
                )
              }
              detail={
                selected && (
                  <Detail
                    task={selected}
                    message=""
                    disabled={locked}
                    open={open}
                    assign={(assignee) =>
                      update(
                        { assignee },
                        selected.key +
                          (assignee
                            ? " assigned to " + assignee + "."
                            : " unassigned."),
                      )
                    }
                    controls={
                      <StatusField
                        task={selected}
                        rows={rows}
                        disabled={locked}
                        change={(status) =>
                          update({ status }, selected.key + " · " + status)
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
                          <Button onClick={() => launch("edit")}>
                            Edit task
                          </Button>
                          <Button onClick={() => launch("move")}>
                            Move branch
                          </Button>
                          <Button onClick={() => launch("access")}>
                            Branch access
                          </Button>
                        </div>
                      </>
                    }
                    add={
                      !closed(selected) && (
                        <Button
                          disabled={locked}
                          onClick={() => launch("subtask")}
                        >
                          <Plus aria-hidden />
                          Add subtask
                        </Button>
                      )
                    }
                    thread={
                      <Conversation
                        key={selected.key}
                        taskKey={selected.key}
                        notes={notes[selected.key] ?? []}
                        draft={drafts[selected.key] ?? ""}
                        setDraft={(text) =>
                          setDrafts({ ...drafts, [selected.key]: text })
                        }
                        disabled={locked}
                        post={(note, invited) => {
                          setNotes({
                            ...notes,
                            [selected.key]: [
                              ...(notes[selected.key] ?? []),
                              note,
                            ],
                          });
                          setAccess({
                            ...access,
                            [selected.key]: [
                              ...new Set([
                                ...(access[selected.key] ?? []),
                                ...invited,
                              ]),
                            ],
                          });
                        }}
                      />
                    }
                  >
                    {sorted.filter((t) => t.parent === selected.key)}
                  </Detail>
                )
              }
            />
          )}
          {modal === "filters" ? (
            <FilterForm
              filter={filter}
              rows={group}
              close={close}
              apply={(next) => {
                reset(queue, next);
                close();
              }}
            />
          ) : modal === "new" || modal === "subtask" || modal === "edit" ? (
            <Editor
              task={modal === "edit" ? selected : undefined}
              parent={modal === "subtask" ? selected : undefined}
              queue={queue}
              conflict={conflict}
              initial={editorState}
              close={close}
              save={(values) => {
                if (modal === "edit") {
                  update(values, selected!.key + " updated.");
                  setConflict(false);
                } else {
                  const key =
                    queue +
                    "-" +
                    (1 +
                      Math.max(
                        0,
                        ...rows
                          .filter((t) => t.key.startsWith(queue + "-"))
                          .map((t) => Number(t.key.split("-")[1])),
                      ));
                  setRows([
                    ...rows,
                    {
                      ...values,
                      queue,
                      key,
                      parent: modal === "subtask" ? selected?.key : undefined,
                      status: "Open",
                    },
                  ]);
                  reset(queue, all, key);
                  notify(key + " created.");
                }
                show(undefined);
                focus(".task-detail h2");
              }}
            />
          ) : (
            modal && (
              <Management
                mode={modal}
                rows={sorted}
                task={selected}
                queue={queue}
                owners={owners}
                access={access}
                close={close}
                save={(change) => {
                  if (change.owners) setOwners(change.owners);
                  if (change.access) setAccess(change.access);
                  if (change.rows)
                    setRows(
                      rows.map((t) =>
                        change.rows!.find((next) => next.key === t.key)!,
                      ),
                    );
                  if (change.queue || change.key) {
                    reset(change.queue ?? queue, all, change.key);
                    show(undefined);
                    focus(change.key ? ".task-detail h2" : ".task-top .action");
                  } else close();
                  notify(change.message);
                }}
              />
            )
          )}
        </div>
      </WorkspaceShell>
    </div>
  );
}
