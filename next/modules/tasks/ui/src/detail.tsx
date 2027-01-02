import type { ReactNode } from "react";
import { Select } from "@tariboy/design-system";
import { ArrowUpLeft, ChevronRight } from "lucide-react";
import { Avatar, Status, assignees, type Task } from "./data";
import { ReplyRequests } from "./replies";
export function Detail({
  task,
  position,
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
  dismiss,
}: {
  task: Task;
  position?: string;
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
  dismiss?: (name: string) => void;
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
        <span className="detail-position">{position}</span>
        {actions}
      </div>
      <h2 tabIndex={-1}>{task.title}</h2>
      <div className="task-responsible">
        <div>Status{controls ?? <Status status={task.status} />}</div>
        <div>
          Priority
          <span>
            <b className="ledger-priority" data-rank={task.priority}>
              {task.priority}
            </b>
          </span>
        </div>
        <div>
          Importance<span>{task.importance ?? 0}</span>
        </div>
        <div>
          Assignee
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
        </div>
      </div>
      <div className="task-feedback" role="status">
        {message}
      </div>
      {dismiss && (
        <ReplyRequests
          requests={task.reply_requests}
          disabled={disabled}
          dismiss={dismiss}
        />
      )}
      {task.description && (
        <section>
          <h3>Description</h3>
          <p>{task.description}</p>
        </section>
      )}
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
