import type { ComponentProps } from "react";
import {
  Conversation as Discussion,
  type Note,
  recipients,
} from "../src/conversation";
import { agents } from "./data";
export { type Note };
export function Conversation({
  post,
  ...props
}: Omit<ComponentProps<typeof Discussion>, "agents" | "post"> & {
  post: (note: Note, agents: string[]) => void;
}) {
  return (
    <Discussion
      {...props}
      agents={agents}
      post={async (text) => {
        const names = recipients(text);
        post(
          { author: "customer", text, time: "Just now" },
          names.filter((name) => agents.includes(name)),
        );
        return names.filter((name) => !agents.includes(name));
      }}
    />
  );
}
