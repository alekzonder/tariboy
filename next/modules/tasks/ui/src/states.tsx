import { Button, Panel, FormFooter } from "@tariboy/design-system";
import { type Task, Status } from "./data";
import { ReplyFilter } from "./replies";
import { ChevronDown } from "lucide-react";

export const statuses = [
  "Open",
  "In progress",
  "Waiting",
  "Waiting for subtasks",
  "Done",
  "Cancelled",
];
export function closed(t: Task) {
  return t.status === "Done" || t.status === "Cancelled";
}
export function StatusField({
  task,
  rows,
  change,
  disabled,
}: {
  task: Task;
  rows: Task[];
  change: (status: string) => void;
  disabled: boolean;
}) {
  const blocked = rows.some((t) => t.parent === task.key && !closed(t));
  const ancestor = rows.find((t) => t.key === task.parent);
  const locked = !!(ancestor && closed(ancestor));
  const hint = locked
    ? "Reopen " + task.parent + " first."
    : blocked
      ? "Finish or cancel all subtasks before closing."
      : task.status === "Waiting for subtasks"
        ? "All subtasks resolved. Review this task to close it."
        : "";
  return (
    <>
      <label className="status-field">
        <Status status={task.status} />
        <ChevronDown aria-hidden />
        <select
          aria-label="Task status"
          aria-describedby={hint ? "status-hint" : undefined}
          value={task.status}
          disabled={disabled || locked}
          onChange={(e) => change(e.target.value)}
        >
          {statuses.map((s) => (
            <option
              key={s}
              disabled={
                closed(task)
                  ? s !== "Open"
                  : s === "Waiting for subtasks"
                    ? !blocked
                    : blocked && ["Done", "Cancelled"].includes(s)
              }
            >
              {s}
            </option>
          ))}
        </select>
      </label>
      {hint && <span id="status-hint">{hint}</span>}
    </>
  );
}

export type Filters = {
  status: string;
  assignee: string;
  waitingFor: string;
  parent: string;
};
export const all: Filters = {
  status: "",
  assignee: "",
  waitingFor: "",
  parent: "",
};
export function FilterForm({
  agents,
  filter,
  rows,
  apply,
  close,
}: {
  agents: string[];
  filter: Filters;
  rows: Task[];
  apply: (f: Filters) => void;
  close: () => void;
}) {
  const recipients = new Set([
    "customer",
    ...agents.map((name) => (name === "customer" ? "agent:customer" : name)),
    ...rows.flatMap((row) => row.waiting_for ?? []),
  ]);
  if (filter.waitingFor) recipients.add(filter.waitingFor);
  return (
    <Panel title="Filter tasks" close={close}>
      <form
        className="task-create"
        onSubmit={(e) => {
          e.preventDefault();
          const data = new FormData(e.currentTarget);
          apply({
            status: String(data.get("status")),
            parent: String(data.get("parent")),
            assignee: String(data.get("assignee")),
            waitingFor: String(data.get("waitingFor")),
          });
        }}
      >
        <label>
          Status
          <select name="status" defaultValue={filter.status}>
            <option value="">All statuses</option>
            {statuses.map((s) => (
              <option key={s}>{s}</option>
            ))}
          </select>
        </label>
        <label>
          Assignee
          <select name="assignee" defaultValue={filter.assignee}>
            <option value="">Anyone</option>
            <option value="@none">Unassigned</option>
            {agents.map((a) => (
              <option key={a}>{a}</option>
            ))}
          </select>
        </label>
        <ReplyFilter recipients={[...recipients]} initial={filter.waitingFor} />
        <label>
          Parent
          <select name="parent" defaultValue={filter.parent}>
            <option value="">Any parent</option>
            {rows
              .filter((t) => rows.some((c) => c.parent === t.key))
              .map((t) => (
                <option key={t.key} value={t.key}>
                  {t.key} · {t.title}
                </option>
              ))}
          </select>
        </label>
        <FormFooter>
          <Button type="button" onClick={() => apply(all)}>
            Clear filters
          </Button>
          <Button type="submit" variant="action">
            Apply filters
          </Button>
        </FormFooter>
      </form>
    </Panel>
  );
}

export const notices = {
  loading: ["Loading tasks", "Reading tasks from the server.", ""],
  failed: [
    "Couldn’t load tasks",
    "The server didn’t respond. Your work hasn’t changed.",
    "Try again",
  ],
  missing: [
    "Task unavailable",
    "This task can’t be opened. Check the key or ask the queue owner.",
    "Back to queue",
  ],
  unavailable: [
    "Tasks UI unavailable",
    "Ask your administrator to add the Tasks extension to this UI host.",
    "Check again",
  ],
  incompatible: [
    "Tasks needs an update",
    "Enable Tasks API 1.3 or later to open this workspace.",
    "Check again",
  ],
  noQueues: [
    "Create your first queue",
    "Choose a prefix. DEV creates keys like DEV‑1.",
    "Create queue",
  ],
  empty: [
    "No tasks yet",
    "Create a task to start delegating work in this queue.",
    "Create task",
  ],
  filtered: [
    "No tasks match these filters",
    "Try another status, assignee or parent.",
    "Clear filters",
  ],
};
export function Notice({
  state,
  act,
  server,
  error,
  disabled,
}: {
  state: keyof typeof notices;
  server: string;
  error?: string;
  disabled?: boolean;
  act: () => void;
}) {
  const [title, text, button] = notices[state];
  return (
    <div className="task-empty" role="status">
      <h2>{title}</h2>
      <p>
        {server} · {error || text}
      </p>
      {button ? (
        <Button variant="outlined" onClick={act} disabled={disabled}>
          {button}
        </Button>
      ) : (
        <div className="queue-loading" aria-hidden>
          <i />
          <i />
          <i />
        </div>
      )}
    </div>
  );
}
