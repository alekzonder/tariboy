import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  ArrowUpWideNarrow,
  ChevronRight,
  CircleCheck,
  CircleDashed,
  CirclePause,
  GitFork,
  ListOrdered,
  MessageSquare,
  UserRound,
} from "lucide-react";
import { Avatar, Status, type Task } from "../data";
import "./views.css";

type ViewProps = {
  concept: "A" | "B" | "C";
  rows: Task[];
  step: number;
  selected: Task;
  open: (key: string) => void;
  discussion: ReactNode;
};

const updates = [
  {
    icon: CircleDashed,
    action: "Work started",
    from: "Open",
    to: "In progress",
  },
  {
    icon: CirclePause,
    action: "alice changed the status",
    from: "In progress",
    to: "Waiting",
  },
  {
    icon: MessageSquare,
    action: "New comment",
    from: "",
    to: "alice commented",
  },
  { icon: ArrowUpWideNarrow, action: "Importance changed", from: "3", to: "1" },
  { icon: CircleCheck, action: "Task completed", from: "Waiting", to: "Done" },
];

function Change({ step }: { step: number }) {
  const { from, to } = updates[step];
  return (
    <span className="lv-change">
      {step === 3 && "Importance "}
      {from && (
        <>
          {from} <ArrowRight aria-label="to" size={14} />
        </>
      )}
      <strong>{to}</strong>
    </span>
  );
}

function ActivityStream({
  rows,
  step,
  selected,
  open,
}: Pick<ViewProps, "rows" | "step" | "selected" | "open">) {
  const history: {
    time: string;
    key: string;
    icon: typeof Activity;
    action: string;
    detail?: ReactNode;
  }[] = [
    ...updates
      .slice(0, step + 1)
      .map(({ icon, action }, i) => ({
        time: "10:3" + i,
        key: "DEV-39",
        icon,
        action,
        detail: <Change step={i} />,
      }))
      .reverse(),
    {
      time: "10:27",
      key: "DEV-42",
      icon: MessageSquare,
      action: "mira commented",
    },
    {
      time: "10:21",
      key: "DEV-44",
      icon: UserRound,
      action: "Assigned to ben",
    },
    { time: "10:18", key: "DEV-43", icon: GitFork, action: "Added to DEV-42" },
    {
      time: "10:12",
      key: "DEV-45",
      icon: CircleCheck,
      action: "Task completed",
    },
    {
      time: "10:06",
      key: "DEV-41",
      icon: CirclePause,
      action: "Changed to Waiting",
    },
  ];
  return (
    <div className="lv-stream">
      {history.map(({ time, key, icon: Icon, action, detail }, index) => (
        <button
          key={time}
          className="lv-event"
          onClick={() => open(key)}
          aria-current={
            key === selected.key &&
            index === history.findIndex((e) => e.key === key)
              ? "true"
              : undefined
          }
        >
          <time>{time}</time>
          <span className="lv-mark">
            <Icon size={16} aria-hidden />
          </span>
          <span className="lv-event-body">
            <span className="lv-event-key">
              {key} {index === 0 && <strong>Latest</strong>}
            </span>
            <strong>{action}</strong>
            {detail}
            {time === "10:33" && (
              <span className="lv-move">Queue position #7 → #5</span>
            )}
            <span>{rows.find((row) => row.key === key)?.title}</span>
          </span>
          <ChevronRight size={16} aria-hidden />
        </button>
      ))}
    </div>
  );
}

function Ledger({
  rows,
  selected,
  open,
  concept,
  step,
}: Omit<ViewProps, "discussion">) {
  const list = useRef<HTMLDivElement>(null);
  const anchor = useRef<{ item: HTMLElement; offset: number } | null>(null);
  function remember() {
    const node = list.current!;
    const items = Array.from(node.children) as HTMLElement[];
    const item =
      items.find((row) => row === document.activeElement) ??
      items.find((row) => row.offsetTop + row.offsetHeight > node.scrollTop);
    if (item)
      anchor.current = { item, offset: item.offsetTop - node.scrollTop };
  }
  useLayoutEffect(() => {
    const saved = anchor.current;
    if (saved && list.current?.clientHeight)
      list.current.scrollTop = saved.item.offsetTop - saved.offset;
  }, [step]);
  return (
    <div
      ref={list}
      className="lv-rows"
      onScroll={remember}
      onFocus={remember}
      onBlur={remember}
    >
      {concept !== "C" && (
        <div className="lv-columns" aria-hidden="true">
          <span>#</span>
          <span>Task</span>
          <span>Importance</span>
          <span>Status</span>
          <span>Assignee</span>
        </div>
      )}
      {rows.map((task, i) => (
        <button
          key={task.key}
          className="lv-row"
          onClick={() => open(task.key)}
          aria-current={task.key === selected.key ? "true" : undefined}
        >
          <span className="lv-rank">{String(i + 1).padStart(2, "0")}</span>
          <span className="lv-task">
            <span className="lv-ref">
              {task.parent && (
                <GitFork size={13} aria-label={"Subtask of " + task.parent} />
              )}
              {task.key}
              <span className="lv-priority" data-level={task.priority}>
                {task.priority}
              </span>
              <span className="lv-importance" title="Importance">
                Importance {task.importance ?? 0}
              </span>
              {task.key === "DEV-39" && step > 0 && (
                <strong>{step === 3 ? "↑ 2 places" : "Updated"}</strong>
              )}
            </span>
            <span>{task.title}</span>
          </span>
          {concept !== "C" ? (
            <>
              <span
                className="lv-value"
                aria-label={"Importance " + (task.importance ?? 0)}
              >
                {task.importance ?? 0}
              </span>
              <Status status={task.status} />
              <span className="lv-owner">
                <Avatar name={task.assignee} />
                {task.assignee || "Unassigned"}
              </span>
            </>
          ) : (
            <Status status={task.status} />
          )}
        </button>
      ))}
    </div>
  );
}

function Comparison({ step, position }: { step: number; position: number }) {
  const { from, to } = updates[step];
  return (
    <div className="lv-comparison">
      <div>
        <strong>What changed</strong>
        <time>10:3{step}</time>
      </div>
      {step === 2 ? (
        <span>alice added a comment</span>
      ) : (
        <table>
          <thead>
            <tr>
              <th scope="col">Field</th>
              <th scope="col">Before</th>
              <th scope="col">Now</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <th scope="row">{step === 3 ? "Importance" : "Status"}</th>
              <td>{from}</td>
              <td>{to}</td>
            </tr>
            {step === 3 && (
              <tr>
                <th scope="row">Position</th>
                <td>#{position + 2}</td>
                <td>#{position}</td>
              </tr>
            )}
          </tbody>
        </table>
      )}
    </div>
  );
}

export function Views({
  concept,
  rows,
  step,
  selected,
  open,
  discussion,
}: ViewProps) {
  const [detail, setDetail] = useState(concept === "C");
  const [stream, setStream] = useState(concept === "B");
  const heading = useRef<HTMLHeadingElement>(null);
  const nav = useRef<HTMLDivElement>(null);
  const origin = useRef<HTMLElement | null>(null);
  function show(key: string) {
    origin.current = nav.current?.querySelector(":focus") ?? null;
    open(key);
    setDetail(true);
    requestAnimationFrame(() => {
      if (!nav.current?.clientWidth)
        heading.current?.focus({ preventScroll: true });
      heading.current?.closest(".lv-detail")?.scrollTo(0, 0);
    });
  }
  function back() {
    setDetail(false);
    requestAnimationFrame(() => {
      const previous = origin.current?.isConnected
        ? origin.current
        : nav.current?.querySelector<HTMLElement>('[aria-current="true"]');
      previous?.focus();
    });
  }
  const position = rows.findIndex((row) => row.key === selected.key) + 1;
  const editorTop = useRef<number | undefined>(undefined);
  function rememberDraft() {
    const field = document.activeElement;
    if (field instanceof HTMLTextAreaElement)
      editorTop.current = field.getBoundingClientRect().top;
  }
  useLayoutEffect(() => {
    const field = heading.current
      ?.closest(".lv-detail")
      ?.querySelector("textarea");
    if (!field || field !== document.activeElement) return;
    const container = field.closest<HTMLElement>(".lv-detail")!;
    if (editorTop.current != null)
      container.scrollTop +=
        field.getBoundingClientRect().top - editorTop.current;
    field.form?.scrollIntoView({ block: "nearest" });
    rememberDraft();
  }, [step]);
  const changed = selected.key === "DEV-39";
  const { icon: Icon } = updates[step];
  const summary = (
    <button className="lv-update" onClick={() => show("DEV-39")}>
      <Icon size={17} aria-hidden />
      <span className="lv-id">DEV-39</span>
      <Change step={step} />
      <time>10:3{step}</time>
      <ChevronRight size={15} aria-hidden />
    </button>
  );
  return (
    <div className="lv-layout" data-detail={detail}>
      <div ref={nav} className="lv-navigation">
        <div className="lv-nav-top">
          <div className="lv-heading">
            <h2>{stream ? "DEV activity" : "DEV queue"}</h2>
            {concept === "B" && (
              <button className="lv-toggle" onClick={() => setStream(!stream)}>
                {stream ? (
                  <>
                    <ListOrdered size={16} aria-hidden />
                    Queue
                  </>
                ) : (
                  <>
                    <Activity size={16} aria-hidden />
                    Activity
                  </>
                )}
              </button>
            )}
          </div>
          <div className="lv-count">
            <span>{rows.length} tasks</span>
            <span>
              {rows.filter((row) => row.status.startsWith("Waiting")).length}{" "}
              waiting
            </span>
            <span>
              {rows.filter((row) => row.status === "Done").length} done
            </span>
          </div>
        </div>
        {stream && (
          <button className="lv-first" onClick={() => show(rows[0].key)}>
            <span>First in queue</span> <b>{rows[0].key}</b> {rows[0].title}
            <ChevronRight aria-hidden size={14} />
          </button>
        )}
        {stream ? (
          <ActivityStream {...{ rows, step, selected }} open={show} />
        ) : (
          <>
            {concept !== "C" && summary}
            <Ledger {...{ rows, step, selected, concept }} open={show} />
          </>
        )}
      </div>
      <div
        className="lv-detail"
        onScroll={rememberDraft}
        onFocus={rememberDraft}
      >
        {!changed && <div className="lv-other">{summary}</div>}
        <div className="lv-reading">
          <div className="lv-path">
            <button className="lv-back" onClick={back}>
              <ArrowLeft size={16} aria-hidden />
              {stream ? "Activity" : "Queue"}
            </button>
            <span className="lv-id">{selected.key}</span>
            <span>
              #{position} of {rows.length}
            </span>
          </div>
          <h2 className="lv-title" tabIndex={-1} ref={heading}>
            {selected.title}
          </h2>
          {changed && (
            <div className="lv-latest">
              {concept === "C" ? (
                <Comparison step={step} position={position} />
              ) : (
                <div className="lv-note">
                  <Icon size={18} aria-hidden />
                  <Change step={step} />
                  <time>10:3{step}</time>
                </div>
              )}
            </div>
          )}
          <dl className="lv-fields">
            <div>
              <dt>Status</dt>
              <dd
                key={selected.status}
                className={
                  changed && (step === 1 || step === 4) ? "lv-flash" : undefined
                }
              >
                <Status status={selected.status} />
              </dd>
            </div>
            <div>
              <dt>Priority</dt>
              <dd>
                <span className="lv-priority" data-level={selected.priority}>
                  {selected.priority}
                </span>
              </dd>
            </div>
            <div>
              <dt>Importance</dt>
              <dd className={changed && step === 3 ? "lv-flash" : undefined}>
                {selected.importance ?? 0}
              </dd>
            </div>
            <div>
              <dt>Assignee</dt>
              <dd>
                <Avatar name={selected.assignee} />
                {selected.assignee || "Unassigned"}
              </dd>
            </div>
          </dl>
          <h3 className="lv-caption">Description</h3>
          <p className="lv-copy">{selected.description}</p>
          {discussion}
        </div>
      </div>
    </div>
  );
}
