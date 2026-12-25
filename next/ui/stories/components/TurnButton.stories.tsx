import { TurnButton } from "@tariboy/design-system";
import { example } from "../examples";
export default {
  title: "Components/TurnButton",
  component: TurnButton,
  decorators: [example],
  args: { stopping: false, disabled: false, cancel: () => {} },
};
export const Running = {};
export const Cancelling = { args: { stopping: true } };
