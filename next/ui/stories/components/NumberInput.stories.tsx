import { NumberInput } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/NumberInput",
  component: NumberInput,
  decorators: [fieldExample],
  args: { min: 1, defaultValue: 30, disabled: false },
  parameters: {
    description: "Use the arrow keys to change a numeric value.",
    field: "Every (minutes)",
  },
};
export const Interval = {};
export const Timeout = {
  parameters: { field: "Timeout (seconds)" },
  args: { min: 0, defaultValue: 900 },
};
export const Disabled = { args: { disabled: true } };
