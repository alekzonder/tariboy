import { Select } from "@tariboy/design-system";
import { fieldExample } from "../examples";
export default {
  title: "Components/Select",
  component: Select,
  decorators: [fieldExample],
  args: { options: ["Codex", "Claude Code", "OpenCode"], disabled: false },
  parameters: {
    description: "Choose a value from a fixed list.",
    field: "Harness",
  },
};
export const Harness = {};
export const Image = {
  parameters: { field: "Image" },
  args: { options: ["basic", "developer", "docs"] },
};
export const RecurringRuns = {
  parameters: { field: "Recurring runs" },
  args: { options: ["Off", "Interval", "Schedule"] },
};
export const SessionPolicy = {
  parameters: { field: "Session policy" },
  args: { options: ["Fresh", "Persistent"] },
};
export const PermissionMode = {
  parameters: { field: "Permission mode" },
  args: { options: ["Default", "Read only", "Full access"] },
};
export const Disabled = { args: { disabled: true } };
export const Server = {
  parameters: { field: "Server" },
  args: {
    options: [
      { label: "Studio A", value: "A" },
      { label: "Studio B · Unavailable", value: "B", disabled: true },
    ],
  },
};
