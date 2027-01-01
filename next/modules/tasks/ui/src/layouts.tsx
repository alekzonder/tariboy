import { type ReactNode } from "react";
import {
  ArrowUp,
  ChevronsUp,
  ChevronUp,
  Minus,
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  CornerDownRight,
} from "lucide-react";
import { Button } from "@tariboy/design-system";
import { type Task, Status, Avatar } from "./data";
import "./layouts.css";

type LayoutProps = {
  tasks: Task[];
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
  selected,
  open,
  close,
  detail,
  footer,
  detailed,
}: LayoutProps) {
  return (
    <div className="task-ledger" data-selected={!!selected}>
      <section aria-label="Task queue" className="ledger-list">
        <div className="ledger-labels">
          <span title="Priority, then Importance (0 before 1), then oldest task">
            Rank <ArrowUp aria-hidden />
          </span>
          <span>Key</span>
          <span>Task</span>
          <span>Assignee</span>
        </div>
        {tasks.map((task) => {
          const importance = String(task.importance ?? 0);
          const compact = importance.length <= 3;
          return (
            <Button
              key={task.key}
              className="ledger-row"
              data-task={task.key}
              aria-current={selected?.key === task.key || undefined}
              onClick={() => open(task.key)}
            >
              <span className="ledger-weight">
                <Rank priority={task.priority} />

                {compact && (
                  <small
                    title="Importance"
                    aria-label={"Importance " + importance}
                  >
                    {importance}
                  </small>
                )}
              </span>
              <span className="queue-key">{task.key}</span>
              <span className="ledger-summary">
                <span className="queue-title">{task.title}</span>
                <span className="ledger-context">
                  <Status status={task.status} />
                  {!compact && (
                    <span className="ledger-link">Importance {importance}</span>
                  )}
                  {task.parent && (
                    <span
                      className="ledger-link"
                      title={"Subtask of " + task.parent}
                    >
                      <CornerDownRight aria-hidden />
                      Parent {task.parent}
                    </span>
                  )}
                </span>
              </span>
              <span className="ledger-agent">
                <Avatar name={task.assignee} />
                {task.assignee || "Unassigned"}
              </span>
              <ChevronRight className="ledger-next" aria-hidden />
            </Button>
          );
        })}
        {footer}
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
