import { Activity } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Activity",
  component: Activity,
  decorators: [example],
  args: { state: "Working" },
};
export const Working = { args: { state: "Working" } };
export const Idle = { args: { state: "Idle" } };
export const Stopped = { args: { state: "Stopped" } };
export const Stopping = { args: { state: "Stopping" } };
export const Failed = { args: { state: "Failed" } };
export const Reset = { args: { state: "Reset" } };
export const Paused = { args: { state: "Paused" } };
