import type { ReactNode } from "react";
import { Select } from "@tariboy/design-system";
import { ArrowUpLeft, ChevronRight } from "lucide-react";
import { Avatar, Status, assignees, type Task } from "./data";
export function Detail({
  task,
  agents,
  children,
  controls,
  actions,
  thread,
  add,
  disabled,
  open,
  assign,
  message,
}: {
  task: Task;
  agents: string[];
  children: Task[];
  controls?: ReactNode;
  actions?: ReactNode;
  thread?: ReactNode;
  add?: ReactNode;
  disabled?: boolean;
  open: (key: string) => void;
  assign: (agent: string) => void;
  message: string;
}) {
  const remaining = children.filter(
    (t) => t.status !== "Done" && t.status !== "Cancelled",
  ).length;
  return (
    <article className="task-detail">
      {task.parent && (
        <button className="task-parent" onClick={() => open(task.parent!)}>
          <ArrowUpLeft aria-hidden />
          Back to {task.parent}
        </button>
      )}
      <div className="task-meta">
        <span className="detail-key">{task.key}</span>
        <b>{task.priority}</b>
        {controls ?? <Status status={task.status} />} {actions}
      </div>
      <h2 tabIndex={-1}>{task.title}</h2>
      <div className="task-responsible">
        <span>Assignee</span>
        <label>
          <Avatar name={task.assignee} />
          <Select
            aria-label="Assignee"
            disabled={disabled}
            value={task.assignee}
            options={assignees(agents, task.assignee)}
            onChange={(event) => assign(event.target.value)}
          />
        </label>

        <span className="detail-importance">
          Importance {task.importance ?? 0}
        </span>
      </div>
      <div className="task-feedback" role="status">
        {message}
      </div>
      {task.description && <p>{task.description}</p>}
      {(add || children.length > 0) && (
        <section>
          <h3>
            Subtasks {remaining > 0 && <span>{remaining} remaining</span>}
            {add}
          </h3>
          {!!children.length && (
            <div className="task-tree">
              {children.map((child) => (
                <button
                  key={child.key}
                  data-child={child.key}
                  onClick={() => open(child.key)}
                >
                  <span className="task-child-key">{child.key}</span>{" "}
                  <span className="task-child-title">{child.title}</span>{" "}
                  <Status status={child.status} />{" "}
                  <span className="task-owner">
                    {child.assignee || "Unassigned"}
                  </span>
                  <ChevronRight aria-hidden />
                </button>
              ))}
            </div>
          )}
        </section>
      )}
      {thread}
    </article>
  );
}
