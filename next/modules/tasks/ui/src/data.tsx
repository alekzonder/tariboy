import {
  Circle,
  CircleX,
  CircleCheck,
  CircleDashed,
  CirclePause,
  GitFork,
  UserRound,
} from "lucide-react";
import type { SchemaTasksItemsTask } from "@tariboy/tasks-client";

export type Task = Pick<
  SchemaTasksItemsTask,
  "key" | "title" | "priority" | "assignee" | "description" | "queue"
> &
  Partial<Pick<SchemaTasksItemsTask, "waiting_for" | "reply_requests">> & {
    parent?: string;
    importance?: number | bigint;
    version?: bigint;
    status: string;
  };

export const priorities = ["P0", "P1", "P2", "P3"];

const marks = {
  Open: [Circle, "open"],
  "In progress": [CircleDashed, "working"],
  Waiting: [CirclePause, "wait"],
  "Waiting for subtasks": [GitFork, "wait"],
  Done: [CircleCheck, "done"],
  Cancelled: [CircleX, "open"],
} as const;
export function Status({ status }: { status: string }) {
  const [Icon, tone] = marks[status as keyof typeof marks] ?? marks.Open;
  return (
    <span className="task-status" style={{ color: "var(--task-" + tone + ")" }}>
      <Icon aria-hidden />
      {status}
    </span>
  );
}
export function Avatar({ name }: { name: string }) {
  return (
    <span
      className="task-avatar"
      data-tone={
        name
          ? (name.charCodeAt(0) + name.charCodeAt(name.length - 1)) % 3
          : undefined
      }
      aria-hidden
    >
      {name ? name[0].toUpperCase() : <UserRound />}
    </span>
  );
}

export function assignees(agents: string[], current = "") {
  const options =
    current && !agents.includes(current) ? [current, ...agents] : agents;
  return [{ value: "", label: "Unassigned" }, ...options];
}
