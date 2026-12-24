import { Checkbox } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/Checkbox",
  component: Checkbox,
  decorators: [fieldExample],
  args: { label: "On incoming mail", disabled: false },
};
export const Off = {};
export const On = { args: { defaultChecked: true } };
export const Disabled = { args: { disabled: true, defaultChecked: true } };
