import { useLayoutEffect, useRef, type ReactNode } from "react";
import {
  ArrowRight,
  Activity,
  ChevronsUp,
  ChevronUp,
  Minus,
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  GitFork,
} from "lucide-react";
import { Button } from "@tariboy/design-system";
import { type Task, Status, Avatar } from "./data";
import type { Update } from "./live";
import { WaitingFor } from "./replies";
import "./layouts.css";

type LayoutProps = {
  tasks: Task[];
  update?: Update;
  selected?: Task;
  open: (key: string) => void;
  close: () => void;
  detail: ReactNode;
  footer?: ReactNode;
  detailed?: boolean;
};

const rankIcons: Record<string, typeof Minus> = {
  P0: ChevronsUp,
  P1: ChevronUp,
  P2: Minus,
  P3: ChevronDown,
};

export function Rank({ priority }: { priority: string }) {
  const Icon = rankIcons[priority] ?? Minus;
  return (
    <span className="task-rank" data-rank={priority}>
      <Icon aria-hidden />
      {priority}
    </span>
  );
}

export function Ledger({
  tasks,
  update,
  selected,
  open,
  close,
  detail,
  footer,
  detailed,
}: LayoutProps) {
  const list = useRef<HTMLDivElement>(null);
  const anchor = useRef<{ row: HTMLElement; offset: number } | undefined>(
    undefined,
  );
  function remember() {
    const node = list.current!;
    const rows = node.querySelectorAll<HTMLElement>("[data-task]");
    const top = node.scrollTop + node.firstElementChild!.clientHeight;
    const row =
      node.querySelector<HTMLElement>("[data-task]:focus") ??
      Array.from(rows).find((item) => item.offsetTop + item.offsetHeight > top);
    if (row) anchor.current = { row, offset: row.offsetTop - node.scrollTop };
  }
  useLayoutEffect(() => {
    const saved = anchor.current;
    const node = list.current!;
    if (saved?.row.isConnected && node.clientHeight)
      node.scrollTop = saved.row.offsetTop - saved.offset;
  }, [update]);
  return (
    <div className="task-ledger" data-selected={!!selected}>
      <section aria-label="Task queue" className="ledger-list">
        {update && (
          <Button className="ledger-update" onClick={() => open(update.key)}>
            <Activity aria-hidden />
            <strong>{update.key}</strong>
            <span>
              {update.from && (
                <>
                  {update.from}
                  <ArrowRight aria-label="to" />
                </>
              )}
              <b>{update.to}</b>
            </span>
            <time>{update.time}</time>
            <ChevronRight aria-hidden />
          </Button>
        )}
        <div
          className="ledger-rows"
          ref={list}
          onScroll={remember}
          onFocus={remember}
          onBlur={remember}
        >
          <div className="ledger-labels">
            <span title="Priority, then Importance (0 before 1), then oldest task">
              #
            </span>
            <span>Task</span>
            <span>Importance</span>
            <span>Status</span>
            <span>Assignee</span>
          </div>
          {tasks.map((task, i) => {
            const importance = String(task.importance ?? 0);
            return (
              <Button
                key={task.key}
                className="ledger-row"
                data-task={task.key}
                aria-current={selected?.key === task.key || undefined}
                onClick={() => open(task.key)}
              >
                <span className="queue-key">
                  {String(i + 1).padStart(2, "0")}
                </span>
                <span className="ledger-summary">
                  <span className="queue-key">
                    {task.parent && (
                      <GitFork aria-label={"Subtask of " + task.parent} />
                    )}
                    {task.key}
                    <span className="ledger-priority" data-rank={task.priority}>
                      {task.priority}
                    </span>
                    <span
                      className="ledger-inline"
                      data-long={importance.length > 8}
                    >
                      Importance {importance}
                    </span>
                    {task.key === update?.key && (
                      <strong>{update.movement ?? "Updated"}</strong>
                    )}
                  </span>
                  <span className="queue-title">{task.title}</span>
                  <WaitingFor names={task.waiting_for} />
                </span>
                <small
                  className="ledger-value"
                  aria-label={"Importance " + importance}
                >
                  {importance.length > 8 ? "" : importance}
                </small>
                <Status status={task.status} />
                <span className="ledger-agent">
                  <Avatar name={task.assignee} />
                  {task.assignee || "Unassigned"}
                </span>
              </Button>
            );
          })}
          {footer}
        </div>
      </section>
      {selected && (
        <div className="ledger-detail" key={selected.key}>
          <div className="ledger-context-bar">
            <Button className="ledger-back" onClick={close}>
              <ArrowLeft aria-hidden />
              Back to queue
            </Button>
            {detailed && <span className="queue-key">{selected.key}</span>}
          </div>
          {detail}
        </div>
      )}
    </div>
  );
}
