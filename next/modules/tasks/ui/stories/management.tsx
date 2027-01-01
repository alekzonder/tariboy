import type { ComponentProps } from "react";
import { Management as Manage } from "../src/management";
import { agents } from "./data";
export { type ManagementMode } from "../src/management";
export function Management(
  props: Omit<ComponentProps<typeof Manage>, "agents">,
) {
  return <Manage {...props} agents={agents} />;
}
