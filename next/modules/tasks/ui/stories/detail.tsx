import type { ComponentProps } from "react";
import { Detail as TaskDetail } from "../src/detail";
import { Avatar, agents, discussion, type Task } from "./data";
import { Editor } from "./editor";
export function Detail(
  props: Omit<ComponentProps<typeof TaskDetail>, "agents">,
) {
  const { task, thread } = props;
  return (
    <TaskDetail
      {...props}
      agents={agents}
      thread={
        thread ??
        (task.key === "DEV-42" && (
          <section>
            <h3>Discussion</h3>
            {discussion.map(([name, time, text]) => (
              <div className="task-note" key={time}>
                <Avatar name={name} />
                <div>
                  <strong>{name}</strong> <time>{time}</time>
                  <p>{text}</p>
                </div>
              </div>
            ))}
          </section>
        ))
      }
    />
  );
}
export function Create({
  queue,
  close,
  create,
}: {
  queue: string;
  close: () => void;
  create: (task: Omit<Task, "key">) => void;
}) {
  return (
    <Editor
      queue={queue}
      close={close}
      save={(values) => create({ ...values, queue, status: "Open" })}
      conflict={false}
    />
  );
}
