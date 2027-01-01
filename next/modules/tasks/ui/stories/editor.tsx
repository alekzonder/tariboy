import { useEffect, type ComponentProps } from "react";
import { Editor as Form } from "../src/editor";
import { agents } from "./data";
export function Editor({
  task,
  conflict,
  initial,
  save,
  ...props
}: Pick<
  ComponentProps<typeof Form>,
  "task" | "parent" | "queue" | "close" | "save"
> & { conflict: boolean; initial?: "saving" | "validation" }) {
  const title = "Review the retry trace";
  useEffect(() => {
    if (initial !== "saving") return;
    const timer = setTimeout(
      () =>
        save({
          title,
          description: "",
          priority: "P2",
          importance: BigInt(0),
          assignee: "",
        }),
      3000,
    );
    return () => clearTimeout(timer);
  }, [initial, save]);
  return (
    <Form
      {...props}
      task={task}
      agents={agents}
      server="Studio A"
      conflict={
        task && conflict
          ? { ...task, title: task.title + " on staging" }
          : undefined
      }
      initialTitle={initial === "saving" ? title : undefined}
      saving={initial === "saving"}
      invalidTitle={initial === "validation"}
      save={save}
    />
  );
}
