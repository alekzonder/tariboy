import type { ComponentProps } from "react";
import { FilterForm as Form, Notice as Message } from "../src/states";
import { agents } from "./data";
export {
  StatusField,
  all,
  notices,
  statuses,
  closed,
  type Filters,
} from "../src/states";
export function FilterForm({
  filter,
  apply,
  ...props
}: Omit<ComponentProps<typeof Form>, "agents">) {
  return (
    <Form
      {...props}
      agents={agents}
      filter={{
        ...filter,
        assignee: filter.assignee === "none" ? "@none" : filter.assignee,
      }}
      apply={(f) =>
        apply({ ...f, assignee: f.assignee === "@none" ? "none" : f.assignee })
      }
    />
  );
}
export function Notice(props: Omit<ComponentProps<typeof Message>, "server">) {
  return <Message {...props} server="Studio A" />;
}
