import { TimeInput } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/TimeInput",
  component: TimeInput,
  decorators: [fieldExample],
  args: { defaultValue: "09:00", disabled: false },
  parameters: { description: "", field: "Daily at (UTC)" },
};
export const Scheduled = {};
export const Empty = { args: { defaultValue: "" } };
export const Disabled = { args: { disabled: true } };
