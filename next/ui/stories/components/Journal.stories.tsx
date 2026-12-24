import { Journal } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Journal",
  component: Journal,
  decorators: [example],
  args: {
    children: "10:34 core   Iteration started\n10:35 shim   Session connected",
  },
};
export const Logs = {};
export const History = {
  args: {
    children: "prompt · Review the changes\n\nreply · All checks passed.",
  },
};
export const Transcript = {
  args: { children: "GPT-5.4 · #42\n\nprompt\nReview the changes" },
};
export const Empty = { args: { children: "No requests recorded." } };
