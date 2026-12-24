import { SendButton } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/SendButton",
  component: SendButton,
  decorators: [example],
  args: { label: "Send message", disabled: false },
};
export const Enabled = {};
export const Disabled = { args: { disabled: true } };
