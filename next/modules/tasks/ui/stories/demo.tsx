import { useEffect, useRef, useState } from "react";
import {
  Button,
  Disclosure,
  ListItem,
  WorkspaceShell,
} from "@tariboy/design-system";
import { Layers, ListChecks, ListFilter, Plus, Server } from "lucide-react";
import { tasks, Status, type Task } from "./data";
import { Create, Detail } from "./detail";
import { Layout } from "./layouts";
import "./tokens.css";
import "./demo.css";

const states = [
  "Open",
  "In progress",
  "Waiting",
  "Waiting for subtasks",
  "Done",
];
export function TasksDemo({ concept }: { concept: "A" | "B" | "C" }) {
  const [rows, setRows] = useState(tasks);
  const [queue, setQueue] = useState("DEV");
  const [filter, setFilter] = useState("");
  const [origin, setOrigin] = useState<{
    key: string;
    filter: string;
    parentLink: boolean;
  }>();
  const [choice, choose] = useState("");
  const [creating, showForm] = useState(false);
  const [message, notify] = useState("");
  const [wide, setWide] = useState(false);
  const main = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (concept !== "A") return;
    const observer = new ResizeObserver(([entry]) =>
      setWide(entry.contentRect.width >= 900),
    );
    observer.observe(main.current!);
    return () => observer.disconnect();
  }, [concept]);

  const list = rows.filter(
    (t) => t.queue === queue && (!filter || t.status === filter),
  );
  const selected =
    list.find((t) => t.key === choice) ??
    (concept === "C" || wide ? list[0] : undefined);
  function reset(status = "", target = queue) {
    setOrigin(undefined);
    setQueue(target);
    setFilter(status);
    choose("");
    notify("");
  }
  function focus(selector: string) {
    requestAnimationFrame(() =>
      main.current?.querySelector<HTMLElement>(selector)?.focus(),
    );
  }
  function open(key: string, from?: string) {
    if (origin?.key === key) {
      setFilter(origin.filter);
      setOrigin(undefined);
    } else {
      const outside = !list.some((t) => t.key === key);
      const source = from ?? (outside ? selected?.key : undefined);
      setOrigin(
        source ? { key: source, filter, parentLink: !!from } : undefined,
      );
      if (outside) setFilter("");
    }
    notify("");
    choose(key);
    focus(
      selected?.parent === key
        ? '[data-child="' + selected.key + '"]'
        : ".task-detail h2",
    );
  }
  function close() {
    if (origin) setFilter(origin.filter);
    setOrigin(undefined);
    choose("");
    notify("");
    focus(
      origin?.parentLink
        ? '[data-parent-for="' + origin.key + '"]'
        : '[data-task="' + (origin?.key ?? selected?.key) + '"]',
    );
  }
  function assign(agent: string) {
    if (!selected) return;
    setRows(
      rows.map((row) => (row === selected ? { ...row, assignee: agent } : row)),
    );
    notify(
      selected.key + (agent ? " assigned to " + agent + "." : " unassigned."),
    );
  }
  function create(values: Omit<Task, "key">) {
    const key =
      queue +
      "-" +
      (1 +
        Math.max(
          ...rows
            .filter((t) => t.queue === queue)
            .map((t) => Number(t.key.split("-")[1])),
        ));
    setRows(
      [...rows, { ...values, key }].sort((a, b) =>
        a.priority.localeCompare(b.priority),
      ),
    );
    showForm(false);
    reset();
    choose(key);
    focus(".task-detail h2");
    notify(key + " created.");
  }
  return (
    <div className={"tasks-demo concept-" + concept}>
      <WorkspaceShell
        title="Tasks"
        action={
          <span className="task-source">
            <Server aria-hidden /> Studio A · Demo data
          </span>
        }
        sidebar={
          <>
            <ListItem active onClick={() => reset()}>
              <ListChecks aria-hidden />
              Tasks
            </ListItem>
            <Disclosure title="Queues" open>
              {["DEV", "OPS"].map((q) => (
                <ListItem
                  key={q}
                  active={queue === q}
                  onClick={() => reset("", q)}
                >
                  <Layers aria-hidden />
                  {q}
                </ListItem>
              ))}
            </Disclosure>
            <Disclosure title="Status" open>
              {states.map((s) => (
                <ListItem
                  key={s}
                  active={filter === s}
                  onClick={() => reset(filter === s ? "" : s)}
                >
                  <Status status={s} />
                  <span className="task-count">
                    {
                      rows.filter((t) => t.queue === queue && t.status === s)
                        .length
                    }
                  </span>
                </ListItem>
              ))}
            </Disclosure>
          </>
        }
      >
        <div className="task-main" ref={main}>
          <div className="task-top">
            <h1>
              {queue} <span>queue</span>
            </h1>
            <label>
              <ListFilter aria-hidden />
              <select
                aria-label="Filter by status"
                value={filter}
                onChange={(event) => reset(event.target.value)}
              >
                <option value="">All statuses</option>
                {states.map((s) => (
                  <option value={s} key={s}>
                    {s}
                  </option>
                ))}
              </select>
            </label>
            <Button variant="action" onClick={() => showForm(true)}>
              <Plus aria-hidden />
              New task
            </Button>
          </div>
          {list.length ? (
            <Layout
              concept={concept}
              tasks={list}
              selected={selected}
              returning={!!origin}
              open={open}
              close={close}
              detail={
                selected && (
                  <Detail
                    key={selected.key}
                    task={selected}
                    open={open}
                    assign={assign}
                    message={message}
                  >
                    {rows.filter((row) => row.parent === selected.key)}
                  </Detail>
                )
              }
            />
          ) : (
            <div className="task-empty">
              <p role="status">No tasks match these filters.</p>
              <Button
                variant="outlined"
                onClick={() => {
                  reset();
                  focus(".task-top select");
                }}
              >
                Clear filters
              </Button>
            </div>
          )}
          {creating && (
            <Create
              queue={queue}
              close={() => {
                showForm(false);
                focus(".task-top .action");
              }}
              create={create}
            />
          )}
        </div>
      </WorkspaceShell>
    </div>
  );
}
