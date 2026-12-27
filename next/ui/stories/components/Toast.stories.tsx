import { Toast } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Toast",
  component: Toast,
  decorators: [example],
  args: { children: "Settings saved", type: "success" },
};
export const Saved = {};
export const Queued = {
  args: { children: "Mail queued for the next iteration", type: "info" },
};
export const Reset = { args: { children: "Session reset" } };
export const Failed = {
  args: { children: "Could not archive thread.", type: "error" },
};
