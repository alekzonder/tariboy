import { Toast } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/Toast",
  component: Toast,
  decorators: [example],
  args: { children: "Settings saved" },
};
export const Saved = {};
export const Queued = {
  args: { children: "Mail queued for the next iteration" },
};
export const Reset = { args: { children: "Session reset" } };
